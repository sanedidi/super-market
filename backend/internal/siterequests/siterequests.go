// Package siterequests — заявки с сайта super-market.uz. Кнопка
// «Do‘konni ulash» / «Подключить магазин» открывает форму «имя + телефон»
// (Figma «Landing page», Л1–Л6); заявку обрабатывает супер-админ:
// Магазины → «Заявки с сайта» (Figma ЗС1). «Подключить» — обычное создание
// сети с именем и телефоном из заявки.
package siterequests

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/sanedidi/super-market/backend/internal/identity"
	"github.com/sanedidi/super-market/backend/internal/invest"
	"github.com/sanedidi/super-market/backend/internal/platform/apperr"
	"github.com/sanedidi/super-market/backend/internal/platform/db"
	"github.com/sanedidi/super-market/backend/internal/platform/phone"
	"github.com/sanedidi/super-market/backend/internal/tenant"
)

const (
	StatusNew       = "new"       // ждёт звонка
	StatusCallback  = "callback"  // перезвонить
	StatusConnected = "connected" // магазин подключён
	StatusRejected  = "rejected"  // отказ
)

const (
	// Повтор формы с того же номера чаще — молча принимаем, ничего не пишем.
	phoneQuiet = 10 * time.Minute
	// Не больше ipLimit отправок с одного IP за час.
	ipLimit = 5
)

// Кнопки сайта, с которых открывают форму (data-source на сайте).
var sourceNames = map[string]string{
	"header":  "шапка",
	"menu":    "меню на телефоне",
	"hero":    "первый экран",
	"pricing": "тарифы",
	"cta":     "низ страницы",
	"footer":  "подвал",
	"page":    "страница документа",
}

// SourceName — подпись кнопки сайта для панели и Telegram.
func SourceName(s string) string {
	if n, ok := sourceNames[s]; ok {
		return n
	}
	return "сайт"
}

// Notifier — сообщения супер-админам в Telegram.
type Notifier interface {
	SuperAdmins(ctx context.Context, text string) int
}

type Service struct {
	pool   *pgxpool.Pool
	notify Notifier
	log    *slog.Logger
}

func NewService(pool *pgxpool.Pool, n Notifier, log *slog.Logger) *Service {
	return &Service{pool: pool, notify: n, log: log}
}

// Request — заявка с сайта.
type Request struct {
	ID          string    `json:"id"`
	Name        string    `json:"name"`
	Phone       string    `json:"phone"`
	Lang        string    `json:"lang"`
	Source      string    `json:"source"`
	SourceName  string    `json:"source_name"`
	Page        string    `json:"page"`
	Kind        string    `json:"kind"`
	Device      string    `json:"device"`
	Status      string    `json:"status"`
	Comment     string    `json:"comment"`
	Reason      string    `json:"reason"`
	Repeats     int       `json:"repeats"`
	Earlier     int       `json:"earlier"` // прежние заявки с этого номера
	NetworkID   *string   `json:"network_id"`
	NetworkName *string   `json:"network_name"`
	CreatedAt   time.Time `json:"created_at"`
	LastAt      time.Time `json:"last_at"`
	UpdatedAt   time.Time `json:"updated_at"`
	// Только в карточке заявки.
	Owner  *OwnerMatch `json:"owner,omitempty"`
	Events []Event     `json:"events,omitempty"`
}

// OwnerMatch — номер уже есть у владельца сети в Super Market.
type OwnerMatch struct {
	NetworkID   string `json:"network_id"`
	NetworkName string `json:"network_name"`
}

// Event — строка истории заявки.
type Event struct {
	Kind  string    `json:"kind"`
	Text  string    `json:"text"`
	Actor string    `json:"actor"`
	At    time.Time `json:"at"`
}

const requestSelect = `
	SELECT r.id, r.name, r.phone, r.lang, r.source, r.page, r.kind, r.device, r.status,
	       r.comment, r.reason, r.repeats,
	       (SELECT count(*) FROM site_requests o WHERE o.phone = r.phone AND o.created_at < r.created_at)::int,
	       r.network_id, n.name, r.created_at, r.last_at, r.updated_at
	FROM site_requests r LEFT JOIN networks n ON n.id = r.network_id`

func scanRequest(row pgx.Row) (Request, error) {
	var r Request
	err := row.Scan(&r.ID, &r.Name, &r.Phone, &r.Lang, &r.Source, &r.Page, &r.Kind, &r.Device, &r.Status,
		&r.Comment, &r.Reason, &r.Repeats, &r.Earlier, &r.NetworkID, &r.NetworkName, &r.CreatedAt, &r.LastAt, &r.UpdatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return r, errNotFound()
	}
	r.SourceName = SourceName(r.Source)
	return r, err
}

func errNotFound() error {
	return apperr.NotFound("заявка не найдена").Uz("ariza topilmadi")
}

// SubmitInput — форма на сайте.
type SubmitInput struct {
	Name   string `json:"name"`
	Phone  string `json:"phone"`
	Lang   string `json:"lang"`
	Source string `json:"source"`
	Page   string `json:"page"`
	// Скрытое поле: человек его не видит, бот заполняет.
	Website string `json:"website"`
}

// Submit принимает заявку с сайта. Открытая заявка с тем же номером не
// дублируется: повтор отмечается в ней. Возвращает номер в формате E.164.
func (s *Service) Submit(ctx context.Context, in SubmitInput, ip, userAgent string) (string, error) {
	name := strings.Join(strings.Fields(in.Name), " ")
	if n := len([]rune(name)); n < 2 || n > 80 {
		return "", apperr.Validation("name: имя от 2 до 80 символов").Uz("name: ism 2 tadan 80 tagacha belgi").
			WithDetails(map[string]any{"field": "name"})
	}
	ph, err := phone.Normalize(in.Phone)
	if err != nil || !strings.HasPrefix(ph, "+998") {
		return "", apperr.Validation("phone: номер Узбекистана, +998 и 9 цифр").Uz("phone: Oʻzbekiston raqami, +998 va 9 ta raqam").
			WithDetails(map[string]any{"field": "phone"})
	}
	if strings.TrimSpace(in.Website) != "" {
		// Бот: отвечаем как обычно, ничего не сохраняем.
		return ph, nil
	}
	lang := "uz"
	if in.Lang == "ru" {
		lang = "ru"
	}
	source := in.Source
	if _, ok := sourceNames[source]; !ok {
		source = ""
	}
	page := strings.TrimSpace(in.Page)
	if len(page) > 200 || !strings.HasPrefix(page, "/") {
		page = ""
	}
	kind, device := invest.Device(userAgent)
	if len(ip) > 64 {
		ip = ip[:64]
	}

	var (
		r      Request
		notify string
	)
	err = db.InTx(ctx, s.pool, func(tx pgx.Tx) error {
		// Одна отправка за раз на номер: параллельные запросы ждут друг друга.
		if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtext('site_request:' || $1))`, ph); err != nil {
			return err
		}
		if ip != "" {
			var n int
			if err := tx.QueryRow(ctx, `
				SELECT count(*) FROM site_request_events
				WHERE ip = $1 AND kind IN ('created', 'repeat') AND at > now() - interval '1 hour'`, ip).Scan(&n); err != nil {
				return err
			}
			if n >= ipLimit {
				return apperr.New(429, "too_many_requests", "слишком много заявок, попробуйте позже").
					Uz("arizalar juda koʻp, birozdan keyin urinib koʻring")
			}
		}
		var (
			id     string
			lastAt time.Time
		)
		err := tx.QueryRow(ctx, `
			SELECT id, last_at FROM site_requests
			WHERE phone = $1 AND status IN ('new', 'callback')
			ORDER BY created_at DESC LIMIT 1 FOR UPDATE`, ph).Scan(&id, &lastAt)
		switch {
		case err == nil:
			if time.Since(lastAt) < phoneQuiet {
				return nil
			}
			if _, err := tx.Exec(ctx, `
				UPDATE site_requests SET name = $2, lang = $3, source = $4, page = $5, kind = $6, device = $7,
				       repeats = repeats + 1, last_at = now()
				WHERE id = $1`, id, name, lang, source, page, kind, device); err != nil {
				return err
			}
			if _, err := tx.Exec(ctx, `
				INSERT INTO site_request_events (request_id, kind, text, ip) VALUES ($1, 'repeat', $2, $3)`,
				id, fmt.Sprintf("Повторная заявка с сайта (%s, %s)", strings.ToUpper(lang), SourceName(source)), ip); err != nil {
				return err
			}
			notify = "Повторная заявка с сайта"
		case errors.Is(err, pgx.ErrNoRows):
			if err := tx.QueryRow(ctx, `
				INSERT INTO site_requests (name, phone, lang, source, page, kind, device)
				VALUES ($1, $2, $3, $4, $5, $6, $7) RETURNING id`,
				name, ph, lang, source, page, kind, device).Scan(&id); err != nil {
				return err
			}
			if _, err := tx.Exec(ctx, `
				INSERT INTO site_request_events (request_id, kind, text, ip) VALUES ($1, 'created', $2, $3)`,
				id, fmt.Sprintf("Заявка с сайта (%s, %s)", strings.ToUpper(lang), SourceName(source)), ip); err != nil {
				return err
			}
			notify = "Новая заявка с сайта"
		default:
			return err
		}
		r, err = scanRequest(tx.QueryRow(ctx, requestSelect+` WHERE r.id = $1`, id))
		return err
	})
	if err != nil {
		return "", err
	}
	if notify != "" && s.notify != nil {
		text := fmt.Sprintf("%s\n%s, %s\nСайт %s · %s", notify, r.Name, r.Phone, strings.ToUpper(r.Lang), SourceName(r.Source))
		if r.Earlier > 0 {
			text += fmt.Sprintf("\nС этого номера уже было заявок: %d", r.Earlier)
		}
		s.notify.SuperAdmins(ctx, text+"\n\nПозвоните и отметьте результат: Магазины → Заявки с сайта.")
	}
	return ph, nil
}

// Counts — число заявок по вкладкам.
type Counts struct {
	New       int `json:"new"`
	Callback  int `json:"callback"`
	Connected int `json:"connected"`
	Rejected  int `json:"rejected"`
	All       int `json:"all"`
}

// List — заявки для супер-админа: по результату и поиску, свежие сверху.
func (s *Service) List(ctx context.Context, status, q string, limit, offset int) ([]Request, Counts, error) {
	var c Counts
	switch status {
	case "", "all":
		status = ""
	case StatusNew, StatusCallback, StatusConnected, StatusRejected:
	default:
		return nil, c, apperr.Validation("status: new, callback, connected, rejected или all").
			Uz("status: new, callback, connected, rejected yoki all")
	}
	q = strings.TrimSpace(q)
	digits := strings.Map(func(r rune) rune {
		if r >= '0' && r <= '9' {
			return r
		}
		return -1
	}, q)
	rows, err := s.pool.Query(ctx, requestSelect+`
		WHERE ($1 = '' OR r.status = $1)
		  AND ($2 = '' OR r.name ILIKE '%' || $2 || '%' OR ($3 <> '' AND r.phone LIKE '%' || $3 || '%'))
		ORDER BY r.last_at DESC
		LIMIT $4 OFFSET $5`, status, q, digits, limit, offset)
	if err != nil {
		return nil, c, err
	}
	items, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (Request, error) { return scanRequest(row) })
	if err != nil {
		return nil, c, err
	}
	err = s.pool.QueryRow(ctx, `
		SELECT count(*) FILTER (WHERE status = 'new'), count(*) FILTER (WHERE status = 'callback'),
		       count(*) FILTER (WHERE status = 'connected'), count(*) FILTER (WHERE status = 'rejected'), count(*)
		FROM site_requests`).Scan(&c.New, &c.Callback, &c.Connected, &c.Rejected, &c.All)
	return items, c, err
}

// Get — карточка заявки: история и есть ли номер у владельца сети.
func (s *Service) Get(ctx context.Context, id string) (Request, error) {
	r, err := scanRequest(s.pool.QueryRow(ctx, requestSelect+` WHERE r.id = $1`, id))
	if err != nil {
		return r, err
	}
	var m OwnerMatch
	err = s.pool.QueryRow(ctx, `
		SELECT n.id, n.name FROM networks n
		JOIN roles rl ON rl.network_id = n.id AND rl.is_owner
		JOIN employees e ON e.role_id = rl.id
		JOIN users u ON u.id = e.user_id
		WHERE u.phone = $1 ORDER BY n.created_at LIMIT 1`, r.Phone).Scan(&m.NetworkID, &m.NetworkName)
	switch {
	case err == nil:
		r.Owner = &m
	case !errors.Is(err, pgx.ErrNoRows):
		return r, err
	}
	rows, err := s.pool.Query(ctx, `
		SELECT ev.kind, ev.text, COALESCE(NULLIF(e.full_name, ''), u.phone, ''), ev.at
		FROM site_request_events ev
		LEFT JOIN users u ON u.id = ev.actor_id
		LEFT JOIN LATERAL (SELECT full_name FROM employees WHERE user_id = u.id LIMIT 1) e ON true
		WHERE ev.request_id = $1 ORDER BY ev.at, ev.id`, id)
	if err != nil {
		return r, err
	}
	r.Events, err = pgx.CollectRows(rows, pgx.RowToStructByPos[Event])
	return r, err
}

// UpdateInput — результат звонка и комментарий супер-админа.
type UpdateInput struct {
	Status  *string `json:"status"`
	Comment *string `json:"comment"`
	Reason  *string `json:"reason"`
}

var statusText = map[string]string{
	StatusNew:       "Новая",
	StatusCallback:  "Перезвонить",
	StatusConnected: "Подключён",
	StatusRejected:  "Отказ",
}

// Update меняет результат (кроме «Подключён» — он ставится созданием сети)
// и комментарий.
func (s *Service) Update(ctx context.Context, admin *identity.Principal, id string, in UpdateInput) (Request, error) {
	err := db.InTx(ctx, s.pool, func(tx pgx.Tx) error {
		var status, comment, reason string
		err := tx.QueryRow(ctx, `SELECT status, comment, reason FROM site_requests WHERE id = $1 FOR UPDATE`, id).
			Scan(&status, &comment, &reason)
		if errors.Is(err, pgx.ErrNoRows) {
			return errNotFound()
		}
		if err != nil {
			return err
		}
		var events [][2]string
		if in.Comment != nil {
			c := strings.TrimSpace(*in.Comment)
			if len([]rune(c)) > 1000 {
				return apperr.Validation("comment: не длиннее 1000 символов").Uz("comment: 1000 belgidan oshmasin")
			}
			if c != comment {
				comment = c
				events = append(events, [2]string{"comment", "Комментарий: " + orDash(c)})
			}
		}
		if in.Status != nil && *in.Status != status {
			next := *in.Status
			switch next {
			case StatusNew, StatusCallback:
				reason = ""
			case StatusRejected:
				if in.Reason == nil || strings.TrimSpace(*in.Reason) == "" {
					return apperr.Validation("reason: напишите причину отказа").Uz("reason: rad etish sababini yozing")
				}
				reason = strings.TrimSpace(*in.Reason)
				if len([]rune(reason)) > 500 {
					return apperr.Validation("reason: не длиннее 500 символов").Uz("reason: 500 belgidan oshmasin")
				}
			case StatusConnected:
				return apperr.Validation("status: «Подключён» ставится созданием сети — кнопка «Подключить»").
					Uz("status: «Ulangan» tarmoq yaratilganda qoʻyiladi — «Ulash» tugmasi")
			default:
				return apperr.Validation("status: new, callback или rejected").Uz("status: new, callback yoki rejected")
			}
			if status == StatusConnected {
				return apperr.Conflict("already_connected", "магазин по заявке уже подключён").Uz("ariza boʻyicha doʻkon allaqachon ulangan")
			}
			t := "Результат: " + statusText[next]
			if next == StatusRejected {
				t += ". Причина: " + reason
			}
			events = append(events, [2]string{"status", t})
			status = next
		}
		if len(events) == 0 {
			return nil
		}
		if _, err := tx.Exec(ctx, `
			UPDATE site_requests SET status = $2, comment = $3, reason = $4, updated_at = now(), updated_by = $5
			WHERE id = $1`, id, status, comment, reason, admin.UserID); err != nil {
			return err
		}
		for _, e := range events {
			if _, err := tx.Exec(ctx, `
				INSERT INTO site_request_events (request_id, kind, text, actor_id) VALUES ($1, $2, $3, $4)`,
				id, e[0], e[1], admin.UserID); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return Request{}, err
	}
	return s.Get(ctx, id)
}

func orDash(s string) string {
	if s == "" {
		return "удалён"
	}
	return s
}

// Connect — «Подключить»: обычное создание сети; пустые владелец и телефон —
// из заявки. Заявка становится «Подключён» и связывается с сетью.
func (s *Service) Connect(ctx context.Context, admin *identity.Principal, id string, in tenant.CreateNetworkInput) (Request, error) {
	if in.Kind == "" {
		in.Kind = "single"
	}
	if in.Kind != "single" && in.Kind != "chain" {
		return Request{}, apperr.Validation("kind: одиночный магазин или сеть").Uz("kind: yakka doʻkon yoki tarmoq")
	}
	err := db.InTx(ctx, s.pool, func(tx pgx.Tx) error {
		var status, name, ph string
		err := tx.QueryRow(ctx, `SELECT status, name, phone FROM site_requests WHERE id = $1 FOR UPDATE`, id).Scan(&status, &name, &ph)
		if errors.Is(err, pgx.ErrNoRows) {
			return errNotFound()
		}
		if err != nil {
			return err
		}
		if status == StatusConnected {
			return apperr.Conflict("already_connected", "магазин по заявке уже подключён").Uz("ariza boʻyicha doʻkon allaqachon ulangan")
		}
		if strings.TrimSpace(in.OwnerName) == "" {
			in.OwnerName = name
		}
		if strings.TrimSpace(in.OwnerPhone) == "" {
			in.OwnerPhone = ph
		}
		netID, err := tenant.CreateNetworkTx(ctx, tx, in)
		if err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `
			UPDATE site_requests SET status = 'connected', reason = '', network_id = $2, updated_at = now(), updated_by = $3
			WHERE id = $1`, id, netID, admin.UserID); err != nil {
			return err
		}
		_, err = tx.Exec(ctx, `
			INSERT INTO site_request_events (request_id, kind, text, actor_id) VALUES ($1, 'connected', $2, $3)`,
			id, fmt.Sprintf("Подключён: создана сеть «%s»", strings.TrimSpace(in.Name)), admin.UserID)
		return err
	})
	if err != nil {
		return Request{}, err
	}
	return s.Get(ctx, id)
}
