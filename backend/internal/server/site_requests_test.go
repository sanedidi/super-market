package server_test

import (
	"context"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/sanedidi/super-market/backend/internal/identity"
	"github.com/sanedidi/super-market/backend/internal/server"
)

// TestSiteRequests — форма «Do‘konni ulash» на super-market.uz (Figma «Landing
// page», Л1–Л6) и раздел супер-админа «Заявки с сайта» (ЗС1): проверка полей,
// скрытое поле от ботов, повтор с того же номера, предел с одного IP,
// Telegram супер-админам, результат звонка, подключение созданием сети.
func TestSiteRequests(t *testing.T) {
	pool := freshDB(t)
	ctx := context.Background()
	cfg := testConfig()
	cfg.DevOTPCode = "111111"
	tg := &fakeTelegram{}
	app, err := server.Build(ctx, cfg, pool, tg, quietLog())
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(app.Handler)
	t.Cleanup(srv.Close)
	a := api{t: t, srv: srv, pool: pool}
	adminTok, _ := a.login("+998900000001", identity.AppAdmin)
	if _, err := pool.Exec(ctx, `INSERT INTO telegram_links (phone, chat_id, tg_user_id) VALUES ('+998900000001', 1001, 1001)`); err != nil {
		t.Fatal(err)
	}
	count := func(q string, args ...any) int {
		t.Helper()
		var n int
		if err := pool.QueryRow(ctx, q, args...).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	send := func(name, phone string, extra map[string]any) resp {
		body := map[string]any{"name": name, "phone": phone, "lang": "uz", "source": "hero", "page": "/"}
		for k, v := range extra {
			body[k] = v
		}
		return a.do("POST", "/public/store-requests", "", body)
	}

	// Проверка полей.
	if r := a.expect(send("A", "+998901234567", nil), 400, "short name"); errDetails(r)["field"] != "name" {
		t.Fatalf("short name = %v", r.Body)
	}
	if r := a.expect(send("Aziz", "+79161234567", nil), 400, "not uz"); errDetails(r)["field"] != "phone" {
		t.Fatalf("not uz = %v", r.Body)
	}
	a.expect(send("Aziz", "90 123 45", nil), 400, "short phone")
	a.expect(a.do("POST", "/public/store-requests", "", map[string]any{"name": "Aziz", "phone": "901234567", "x": 1}), 400, "unknown field")

	// Бот заполнил скрытое поле — ответ как обычно, ничего не сохранено.
	a.expect(send("Bot", "+998901111111", map[string]any{"website": "http://spam"}), 200, "honeypot")
	if n := count(`SELECT count(*)::int FROM site_requests`); n != 0 {
		t.Fatalf("honeypot saved %d", n)
	}

	// Новая заявка → Telegram супер-админу.
	if r := a.expect(send("  Aziz   Karimov ", "90 123-45-67", nil), 200, "submit"); r.str("phone") != "+998901234567" {
		t.Fatalf("submit = %v", r.Body)
	}
	tg.mu.Lock()
	if len(tg.sent) != 1 || tg.sent[0].chatID != 1001 || !strings.Contains(tg.sent[0].text, "Новая заявка с сайта") ||
		!strings.Contains(tg.sent[0].text, "Aziz Karimov, +998901234567") || !strings.Contains(tg.sent[0].text, "первый экран") {
		t.Fatalf("telegram = %+v", tg.sent)
	}
	tg.mu.Unlock()

	// Сразу ещё раз с того же номера — та же заявка, без повтора и сообщения.
	a.expect(send("Aziz Karimov", "+998901234567", nil), 200, "quiet repeat")
	if n := count(`SELECT count(*)::int FROM site_requests`); n != 1 {
		t.Fatalf("requests = %d", n)
	}
	// Через 10 минут — повтор в той же заявке.
	if _, err := pool.Exec(ctx, `UPDATE site_requests SET last_at = now() - interval '11 minutes'`); err != nil {
		t.Fatal(err)
	}
	a.expect(send("Aziz", "+998901234567", map[string]any{"lang": "ru", "source": "pricing", "page": "/ru"}), 200, "repeat")
	if n := count(`SELECT repeats FROM site_requests`); n != 1 {
		t.Fatalf("repeats = %d", n)
	}
	tg.mu.Lock()
	if len(tg.sent) != 2 || !strings.Contains(tg.sent[1].text, "Повторная заявка") {
		t.Fatalf("repeat telegram = %+v", tg.sent)
	}
	tg.mu.Unlock()

	// Ещё три номера; шестая отправка с того же IP за час — 429.
	a.expect(send("Dilnoza", "+998974102218", map[string]any{"lang": "ru"}), 200, "b")
	a.expect(send("Bekzod", "+998935551240", nil), 200, "c")
	a.expect(send("Jasur", "+998998700531", map[string]any{"source": "bogus", "page": "http://evil"}), 200, "d")
	if r := a.expect(send("Olim", "+998901112233", nil), 429, "ip limit"); errCode(r) != "too_many_requests" {
		t.Fatalf("ip limit = %v", r.Body)
	}

	// Список: только супер-админ.
	a.expect(a.do("GET", "/admin/site-requests", "", nil), 401, "anon")
	l := a.expect(a.do("GET", "/admin/site-requests", adminTok, map[string]any(nil)), 200, "list all")
	if len(l.items()) != 4 {
		t.Fatalf("list = %v", l.Body)
	}
	counts, _ := l.Body["counts"].(map[string]any)
	if counts["new"] != float64(4) || counts["all"] != float64(4) {
		t.Fatalf("counts = %v", counts)
	}
	first := l.items()[0]
	if first["phone"] != "+998998700531" || first["source"] != "" || first["page"] != "" {
		t.Fatalf("sanitized = %v", first)
	}
	if s := a.expect(a.do("GET", "/admin/site-requests?q=90+123", adminTok, nil), 200, "search phone"); len(s.items()) != 1 || s.items()[0]["name"] != "Aziz" {
		t.Fatalf("search phone = %v", s.Body)
	}
	if s := a.expect(a.do("GET", "/admin/site-requests?q=dilno", adminTok, nil), 200, "search name"); len(s.items()) != 1 {
		t.Fatalf("search name = %v", s.Body)
	}
	a.expect(a.do("GET", "/admin/site-requests?status=bogus", adminTok, nil), 400, "bad status")

	var aziz, dilnoza string
	for _, it := range l.items() {
		switch it["phone"] {
		case "+998901234567":
			aziz = it["id"].(string)
			if it["lang"] != "ru" || it["source_name"] != "тарифы" || it["repeats"] != float64(1) {
				t.Fatalf("aziz = %v", it)
			}
		case "+998974102218":
			dilnoza = it["id"].(string)
		}
	}

	// Карточка, результат звонка, комментарий, отказ только с причиной.
	c := a.expect(a.do("GET", "/admin/site-requests/"+aziz, adminTok, nil), 200, "get")
	if ev, _ := c.Body["events"].([]any); len(ev) != 2 || c.Body["owner"] != nil {
		t.Fatalf("card = %v", c.Body)
	}
	u := a.expect(a.do("PATCH", "/admin/site-requests/"+aziz, adminTok, map[string]any{"status": "callback", "comment": "После 18:00"}), 200, "callback")
	if u.str("status") != "callback" || u.str("comment") != "После 18:00" {
		t.Fatalf("callback = %v", u.Body)
	}
	a.expect(a.do("PATCH", "/admin/site-requests/"+aziz, adminTok, map[string]any{"status": "rejected"}), 400, "reject without reason")
	a.expect(a.do("PATCH", "/admin/site-requests/"+aziz, adminTok, map[string]any{"status": "connected"}), 400, "connected by hand")
	u = a.expect(a.do("PATCH", "/admin/site-requests/"+aziz, adminTok, map[string]any{"status": "rejected", "reason": "Уже есть касса"}), 200, "reject")
	if u.str("reason") != "Уже есть касса" {
		t.Fatalf("reject = %v", u.Body)
	}
	if ev, _ := u.Body["events"].([]any); len(ev) != 5 {
		t.Fatalf("events = %v", u.Body["events"])
	}

	// Отказ закрыл заявку: тот же номер завтра — новая заявка («было раньше: 1»).
	if _, err := pool.Exec(ctx, `UPDATE site_request_events SET at = at - interval '2 hours'`); err != nil {
		t.Fatal(err)
	}
	a.expect(send("Aziz", "+998901234567", nil), 200, "after reject")
	if n := count(`SELECT count(*)::int FROM site_requests WHERE phone = '+998901234567'`); n != 2 {
		t.Fatalf("aziz requests = %d", n)
	}
	if r := a.expect(a.do("GET", "/admin/site-requests?status=new&q=901234567", adminTok, nil), 200, "earlier"); r.items()[0]["earlier"] != float64(1) {
		t.Fatalf("earlier = %v", r.Body)
	}

	// Подключить: сеть с владельцем из заявки.
	con := a.expect(a.do("POST", "/admin/site-requests/"+dilnoza+"/connect", adminTok, map[string]any{
		"name": "Dilnoza Market", "kind": "single", "owner_login": "dilnoza_market", "owner_password": "k7M-42tq",
	}), 200, "connect")
	if con.str("status") != "connected" || con.str("network_name") != "Dilnoza Market" || con.str("owner", "network_name") != "Dilnoza Market" {
		t.Fatalf("connect = %v", con.Body)
	}
	if n := count(`SELECT count(*)::int FROM networks n JOIN roles r ON r.network_id = n.id AND r.is_owner
		JOIN employees e ON e.role_id = r.id JOIN users u ON u.id = e.user_id
		WHERE n.name = 'Dilnoza Market' AND u.phone = '+998974102218' AND e.full_name = 'Dilnoza'`); n != 1 {
		t.Fatalf("owner = %d", n)
	}
	a.expect(a.do("POST", "/admin/site-requests/"+dilnoza+"/connect", adminTok, map[string]any{"name": "X"}), 409, "connect twice")
	a.expect(a.do("PATCH", "/admin/site-requests/"+dilnoza, adminTok, map[string]any{"status": "new"}), 409, "reopen connected")
}
