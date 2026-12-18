package siterequests

import (
	"log/slog"
	"net"
	"net/http"
	"strings"

	"github.com/go-chi/chi/v5"

	"github.com/sanedidi/super-market/backend/internal/identity"
	"github.com/sanedidi/super-market/backend/internal/platform/httpx"
	"github.com/sanedidi/super-market/backend/internal/tenant"
)

// Module — HTTP-маршруты заявок с сайта.
type Module struct {
	svc  *Service
	auth *identity.Authenticator
	log  *slog.Logger
}

func NewModule(svc *Service, auth *identity.Authenticator, log *slog.Logger) *Module {
	return &Module{svc: svc, auth: auth, log: log}
}

func (m *Module) Routes(r chi.Router) {
	// Без входа: форма «Do‘konni ulash» на super-market.uz.
	r.Post("/public/store-requests", m.submit)

	r.Group(func(r chi.Router) {
		r.Use(m.auth.Require(identity.AppAdmin))
		r.Get("/admin/site-requests", m.list)
		r.Get("/admin/site-requests/{id}", m.get)
		r.Patch("/admin/site-requests/{id}", m.update)
		r.Post("/admin/site-requests/{id}/connect", m.connect)
	})
}

func (m *Module) submit(w http.ResponseWriter, r *http.Request) {
	var in SubmitInput
	if err := httpx.Decode(r, &in); err != nil {
		httpx.Fail(w, r, m.log, err)
		return
	}
	ph, err := m.svc.Submit(r.Context(), in, clientIP(r), r.UserAgent())
	if err != nil {
		httpx.Fail(w, r, m.log, err)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"ok": true, "phone": ph})
}

func (m *Module) list(w http.ResponseWriter, r *http.Request) {
	page := httpx.PageFrom(r)
	items, counts, err := m.svc.List(r.Context(), r.URL.Query().Get("status"), r.URL.Query().Get("q"), page.Limit, page.Offset)
	if err != nil {
		httpx.Fail(w, r, m.log, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"items": items, "counts": counts})
}

func (m *Module) get(w http.ResponseWriter, r *http.Request) {
	httpx.RespondID(w, r, m.log, http.StatusOK, "id", func(id string) (Request, error) {
		return m.svc.Get(r.Context(), id)
	})
}

func (m *Module) update(w http.ResponseWriter, r *http.Request) {
	httpx.RespondBody(w, r, m.log, http.StatusOK, "id", func(id string, in UpdateInput) (Request, error) {
		return m.svc.Update(r.Context(), identity.FromContext(r.Context()), id, in)
	})
}

func (m *Module) connect(w http.ResponseWriter, r *http.Request) {
	httpx.RespondBody(w, r, m.log, http.StatusOK, "id", func(id string, in tenant.CreateNetworkInput) (Request, error) {
		return m.svc.Connect(r.Context(), identity.FromContext(r.Context()), id, in)
	})
}

// clientIP — адрес посетителя. Перед API два nginx (хост и контейнер), и
// второй ставит X-Real-IP на адрес первого, поэтому берём X-Forwarded-For:
// справа налево — первый публичный адрес (его дописал хост-nginx; всё левее
// мог подставить сам посетитель). Нет такого — адрес соединения.
func clientIP(r *http.Request) string {
	parts := strings.Split(r.Header.Get("X-Forwarded-For"), ",")
	for i := len(parts) - 1; i >= 0; i-- {
		ip := net.ParseIP(strings.TrimSpace(parts[i]))
		if ip != nil && !ip.IsLoopback() && !ip.IsPrivate() && !ip.IsUnspecified() {
			return ip.String()
		}
	}
	if host, _, err := net.SplitHostPort(r.RemoteAddr); err == nil {
		return host
	}
	return r.RemoteAddr
}
