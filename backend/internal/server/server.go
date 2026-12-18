// Package server собирает HTTP API из модулей. Используется в cmd/api
// и в сквозных тестах, чтобы тесты проверяли ровно то, что запускается.
package server

import (
	"context"
	"log/slog"
	"net/http"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/sanedidi/super-market/backend/internal/account"
	"github.com/sanedidi/super-market/backend/internal/admin"
	"github.com/sanedidi/super-market/backend/internal/ads"
	"github.com/sanedidi/super-market/backend/internal/ai"
	"github.com/sanedidi/super-market/backend/internal/appversions"
	"github.com/sanedidi/super-market/backend/internal/assistant"
	"github.com/sanedidi/super-market/backend/internal/billing"
	"github.com/sanedidi/super-market/backend/internal/cafe"
	"github.com/sanedidi/super-market/backend/internal/catalog"
	"github.com/sanedidi/super-market/backend/internal/catalognorm"
	"github.com/sanedidi/super-market/backend/internal/debts"
	"github.com/sanedidi/super-market/backend/internal/delivery"
	"github.com/sanedidi/super-market/backend/internal/family"
	"github.com/sanedidi/super-market/backend/internal/field"
	"github.com/sanedidi/super-market/backend/internal/finance"
	"github.com/sanedidi/super-market/backend/internal/i18nadmin"
	"github.com/sanedidi/super-market/backend/internal/identity"
	"github.com/sanedidi/super-market/backend/internal/inventory"
	"github.com/sanedidi/super-market/backend/internal/invest"
	"github.com/sanedidi/super-market/backend/internal/invoices"
	"github.com/sanedidi/super-market/backend/internal/media"
	"github.com/sanedidi/super-market/backend/internal/notify"
	"github.com/sanedidi/super-market/backend/internal/orders"
	"github.com/sanedidi/super-market/backend/internal/payments"
	"github.com/sanedidi/super-market/backend/internal/planapi"
	"github.com/sanedidi/super-market/backend/internal/plans"
	"github.com/sanedidi/super-market/backend/internal/platform/config"
	"github.com/sanedidi/super-market/backend/internal/platform/db"
	"github.com/sanedidi/super-market/backend/internal/platform/events"
	"github.com/sanedidi/super-market/backend/internal/platform/httpx"
	"github.com/sanedidi/super-market/backend/internal/platform/sms"
	"github.com/sanedidi/super-market/backend/internal/platform/telegram"
	"github.com/sanedidi/super-market/backend/internal/pos"
	"github.com/sanedidi/super-market/backend/internal/profile"
	"github.com/sanedidi/super-market/backend/internal/push"
	"github.com/sanedidi/super-market/backend/internal/reports"
	"github.com/sanedidi/super-market/backend/internal/sales"
	"github.com/sanedidi/super-market/backend/internal/setup"
	"github.com/sanedidi/super-market/backend/internal/siterequests"
	"github.com/sanedidi/super-market/backend/internal/staff"
	"github.com/sanedidi/super-market/backend/internal/start"
	"github.com/sanedidi/super-market/backend/internal/summary"
	"github.com/sanedidi/super-market/backend/internal/supply"
	"github.com/sanedidi/super-market/backend/internal/tenant"
	"github.com/sanedidi/super-market/backend/internal/variants"
)

// App — собранное приложение: HTTP-обработчик и сервисы, которые нужны
// worker-у и тестам.
type App struct {
	Handler  http.Handler
	Orders   *orders.Service
	Payments *payments.Service
	Billing  *billing.Service
	Start    *start.Service
	// CatalogNorm — автонормализация каталога (тесты запускают автоматический прогон).
	CatalogNorm *catalognorm.Service
}

// New создаёт обработчик API. tg — отправитель кодов; nil — взять из
// конфига (или работать без бота).
func New(ctx context.Context, cfg config.Config, pool *pgxpool.Pool, tg identity.Sender, log *slog.Logger) (http.Handler, error) {
	app, err := Build(ctx, cfg, pool, tg, log)
	if err != nil {
		return nil, err
	}
	return app.Handler, nil
}

// Build собирает приложение целиком.
func Build(ctx context.Context, cfg config.Config, pool *pgxpool.Pool, tg identity.Sender, log *slog.Logger) (*App, error) {
	if tg == nil && cfg.TelegramBotToken != "" {
		client := telegram.New(cfg.TelegramBotToken, cfg.TelegramAPIURL)
		tg = client
		if cfg.TelegramBotUsername == "" {
			// Имя бота нужно для ссылки t.me/<bot> в ответе «номер не привязан».
			meCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
			me, err := client.GetMe(meCtx)
			cancel()
			if err != nil {
				log.Warn("не удалось узнать имя бота, задайте TELEGRAM_BOT_USERNAME", "err", err)
			} else {
				cfg.TelegramBotUsername = me.Username
				log.Info("telegram-бот подключён", "username", me.Username)
			}
		}
	}
	idSvc := identity.NewService(pool, tg, IdentityConfig(cfg), log)
	// SMS (Eskiz) — коды входа во все приложения и коды долга; Telegram-бот —
	// только супер-админам.
	var smsSender identity.SMSSender
	if SMSOverride != nil {
		smsSender = SMSOverride
	} else if cfg.EskizEmail != "" {
		smsSender = sms.NewEskiz(cfg.EskizAPIURL, cfg.EskizEmail, cfg.EskizPassword, cfg.EskizFrom)
	}
	if smsSender != nil {
		idSvc.WithSMS(smsSender)
	}
	if err := idSvc.EnsureSuperAdmins(ctx, cfg.SuperAdminPhones); err != nil {
		return nil, err
	}
	auth := identity.NewAuthenticator(idSvc, log)

	dlv, pay, ord := OrderServices(cfg, pool, tg, log)
	bill := billing.NewService(pool, notify.New(pool, tg, log), log)
	bill.OnPlanChange(ord.ForgetHomes)

	salesSvc := sales.NewService(pool)
	debtSvc := debts.NewService(pool, smsSender, cfg.DevOTPCode, cfg.JWTSecret, sales.CheckShiftTime, log)
	fcm := PushSender(cfg, log)
	invSvc := inventory.NewService(pool)
	repSvc := reports.NewService(pool)
	finSvc := finance.NewService(pool)
	supplySvc := supply.NewService(pool, invSvc, log).WithFinance(finSvc).WithNotifier(notify.New(pool, tg, log))
	mediaSvc := MediaService(cfg)
	aiSvc := ai.NewService(pool, cfg.JWTSecret)
	aiPhoto := ai.NewPhotoService(aiSvc, mediaSvc, log)
	aiPhoto.Sync = InvoicesSync
	aiPhoto.OFFURL, aiPhoto.SerperURL, aiPhoto.WebAllowPrivate = cfg.OpenFoodFactsURL, cfg.SerperURL, cfg.PhotoWebAllowPrivate
	scans := invoices.NewService(pool, aiSvc, mediaSvc, invSvc, log)
	catSvc := catalog.NewService(pool)
	tenantSvc := tenant.NewService(pool)
	startSvc := start.NewService(pool, aiSvc, mediaSvc, invSvc, catSvc, log)
	varSvc := variants.NewService(pool, catSvc, aiSvc, log)
	// Автонормализация каталога: названия, категории, вариации, модерация.
	normSvc := catalognorm.NewService(pool, aiSvc, catSvc, varSvc, log)
	// Нормализация фото для магазина: очередь photo_jobs, лимит — по тарифу.
	startSvc.Photos = aiPhoto
	aiPhoto.OnStoreDone = startSvc.ApplyStorePhoto
	// Старые фото «Начала работы» (до нормализации) — понемногу, в лимите.
	aiPhoto.Backfill = startSvc.BackfillPhotos
	aiPhoto.Limit = func(ctx context.Context, q db.Querier, networkID string) (*int, error) {
		p, err := plans.Effective(ctx, q, networkID)
		if err != nil {
			return nil, err
		}
		return p.Limit(plans.LimitAIPhotos), nil
	}
	sumSvc := summary.NewService(pool, log)
	// Помощник в панели (тест): чат поверх накладных, остатков и итогов дня.
	assistSvc := assistant.NewService(pool, aiSvc, idSvc, mediaSvc, scans, log)
	if InvoicesSync {
		scans.Sync()
		startSvc.Sync()
		assistSvc.Sync()
	} else {
		// Карточки «Новых», распознанные до автодобавления, — в «Мои товары».
		startSvc.SweepNewItems()
		// Группы вариаций своих товаров: раз в день и после «Провести все».
		varSvc.StartDaily()
		normSvc.StartWorker()
		aiPhoto.StartWorker(context.Background())
		// Фото из сети: «чужие» фото каталога — настоящими.
		aiPhoto.StartWebWorker(context.Background())
		startSvc.OnOwnAdded = func(networkID string) { varSvc.StartNetSuggest(context.Background(), networkID) }
	}
	cafeSvc := cafe.NewService(pool).WithNotifier(notify.New(pool, tg, log))
	storeEvents := events.NewHub(pool, log)
	h := httpx.NewRouter(log, pool,
		identity.NewModule(idSvc, auth, log),
		tenant.NewModule(tenantSvc, auth, log),
		setup.NewModule(setup.NewService(pool, tenantSvc, dlv), auth, log),
		catalog.NewModule(catSvc, auth, log),
		variants.NewModule(varSvc, auth, log),
		catalognorm.NewModule(normSvc, auth, log),
		finance.NewModule(finSvc, auth, log),
		inventory.NewModule(invSvc, auth, log),
		supply.NewModule(supplySvc, idSvc, auth, log),
		sales.NewModule(salesSvc, auth, log),
		cafe.NewModule(cafeSvc, auth, log).WithHub(storeEvents),
		pos.NewModule(pos.NewService(pool, salesSvc).WithDebts(debtSvc).WithCatalog(catSvc), auth, log).
			WithKitchen(cafeSvc, storeEvents),
		debts.NewModule(debtSvc, auth, log),
		orders.NewModule(ord, dlv, pay, auth, log),
		billing.NewModule(bill, auth, log),
		planapi.NewModule(pool, auth, log, ord.ForgetHomes),
		ads.NewModule(ads.NewService(pool), auth, log),
		reports.NewModule(repSvc, auth, log),
		profile.NewModule(profile.NewService(pool, profile.Links{
			Support: supportURL(cfg), Privacy: cfg.PrivacyURL, Offer: cfg.OfferURL, Bot: botURL(cfg),
			CourierTerms: cfg.CourierTermsURL, CourierApp: cfg.CourierAppURL,
		}, fcm != nil), auth, log),
		family.NewModule(family.NewService(pool, ord, dlv, cfg.TelegramBotUsername), auth, log),
		admin.NewModule(admin.NewService(pool, cfg.AcceptTimeout), auth, log),
		push.NewModule(push.NewService(pool, fcm), auth, log),
		media.NewModule(mediaSvc, auth, log),
		ai.NewModule(aiSvc, auth, log).WithPhoto(aiPhoto),
		i18nadmin.NewModule(i18nadmin.NewService(pool, aiSvc), auth, log),
		invoices.NewModule(scans, mediaSvc, auth, log),
		start.NewModule(startSvc, mediaSvc, auth, log),
		summary.NewModule(sumSvc, auth, log),
		assistant.NewModule(assistSvc, auth, log),
		account.NewModule(account.NewService(pool, idSvc, notify.New(pool, tg, log), log), auth, log),
		invest.NewModule(invest.NewService(pool), auth, log),
		// Заявки с сайта: «Do‘konni ulash» → имя и телефон → супер-админ.
		siterequests.NewModule(siterequests.NewService(pool, notify.New(pool, tg, log), log), auth, log),
		appversions.NewModule(appversions.NewService(pool), auth, log),
		staff.NewModule(staff.NewService(pool, invSvc, repSvc, catSvc), auth, log),
		// «SM Продажник»: обход с записью пути, отметки магазинов.
		field.NewModule(field.NewService(pool, supplySvc, log), auth, log),
	)
	// Агент помощника ходит в API панели внутренним запросом — ему нужен весь сервер.
	assistSvc.SetHandler(h)
	return &App{Handler: h, Orders: ord, Payments: pay, Billing: bill, Start: startSvc, CatalogNorm: normSvc}, nil
}

// MediaService — фото в MinIO; без S3_ENDPOINT загрузка выключена.
func MediaService(cfg config.Config) *media.Service {
	var store *media.S3
	if cfg.S3Endpoint != "" {
		store = &media.S3{
			Endpoint:  cfg.S3Endpoint,
			AccessKey: cfg.S3AccessKey,
			SecretKey: cfg.S3SecretKey,
			Bucket:    cfg.S3Bucket,
			HTTP:      &http.Client{Timeout: 60 * time.Second},
		}
	}
	return media.NewService(store, cfg.MediaBaseURL)
}

// PushSender — отправитель FCM, если ключ Firebase задан и читается
// (иначе nil: push выключен). Тесты подменяют его через PushOverride.
func PushSender(cfg config.Config, log *slog.Logger) push.Sender {
	if PushOverride != nil {
		return PushOverride
	}
	creds, err := push.LoadCredentials(cfg.FCMCredentials)
	if err != nil || creds == nil {
		if err != nil {
			log.Error("FCM_CREDENTIALS не читается", "err", err)
		}
		return nil
	}
	f, err := push.NewFCM(creds)
	if err != nil {
		log.Error("FCM_CREDENTIALS не читается", "err", err)
		return nil
	}
	return f
}

// SMSOverride — подмена SMS в тестах.
var SMSOverride identity.SMSSender

// InvoicesSync — распознавать накладные сразу в запросе (тесты).
var InvoicesSync bool

// PushOverride — подмена FCM в тестах.
var PushOverride push.Sender

// botURL — бот, который присылает коды входа.
func botURL(cfg config.Config) string {
	if cfg.TelegramBotUsername == "" {
		return ""
	}
	return "https://t.me/" + cfg.TelegramBotUsername
}

// supportURL — поддержка в Telegram: SUPPORT_URL или сам бот.
func supportURL(cfg config.Config) string {
	if cfg.SupportURL != "" {
		return cfg.SupportURL
	}
	if cfg.TelegramBotUsername != "" {
		return "https://t.me/" + cfg.TelegramBotUsername
	}
	return ""
}

// OrderServices создаёт доставку, платежи и заказы (общие для API и worker).
func OrderServices(cfg config.Config, pool *pgxpool.Pool, tg notify.Sender, log *slog.Logger) (*delivery.Service, *payments.Service, *orders.Service) {
	dlv := delivery.NewService(pool)
	pay := payments.NewService(pool, PaymentsConfig(cfg), log)
	ord := orders.NewService(pool, dlv, pay, notify.New(pool, tg, log), orders.Config{
		PaymentTimeout: cfg.PaymentTimeout,
		AcceptTimeout:  cfg.AcceptTimeout,
		Secret:         cfg.JWTSecret,
	}, log)
	return dlv, pay, ord
}

// PaymentsConfig переводит общий конфиг в настройки платежей.
func PaymentsConfig(cfg config.Config) payments.Config {
	return payments.Config{
		PaymeMerchantID: cfg.PaymeMerchantID,
		PaymeKey:        cfg.PaymeKey,
		PaymeTest:       cfg.PaymeTest,
		ClickServiceID:  cfg.ClickServiceID,
		ClickMerchantID: cfg.ClickMerchantID,
		ClickSecretKey:  cfg.ClickSecretKey,
		ReturnURL:       cfg.PaymentReturnURL,
	}
}

// IdentityConfig переводит общий конфиг в настройки входа.
func IdentityConfig(cfg config.Config) identity.Config {
	reviewPhone, reviewCode, _ := cfg.Review()
	agentPhone, agentCode, _ := cfg.ReviewAgent()
	return identity.Config{
		ReviewPhone:      reviewPhone,
		ReviewCode:       reviewCode,
		AgentReviewPhone: agentPhone,
		AgentReviewCode:  agentCode,
		Secret:           cfg.JWTSecret,
		AccessTTL:        cfg.AccessTTL,
		RefreshTTL:       cfg.RefreshTTL,
		OTPTTL:           cfg.OTPTTL,
		DevOTPCode:       cfg.DevOTPCode,
		BotUsername:      cfg.TelegramBotUsername,
	}
}
