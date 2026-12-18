-- Заявки с сайта super-market.uz: кнопка «Do‘konni ulash» / «Подключить магазин»
-- открывает форму «имя + телефон» (Figma «Landing page», Л1–Л6). Заявки
-- обрабатывает супер-админ: Магазины → «Заявки с сайта» (Figma ЗС1).

CREATE TABLE site_requests (
    id          uuid        PRIMARY KEY DEFAULT gen_random_uuid(),
    name        text        NOT NULL CHECK (btrim(name) <> ''),
    phone       text        NOT NULL,
    -- Язык страницы (uz / ru) и кнопка, с которой открыли форму.
    lang        text        NOT NULL DEFAULT 'uz',
    source      text        NOT NULL DEFAULT '',
    page        text        NOT NULL DEFAULT '',
    -- phone / tablet / computer и подпись «iPhone · Safari».
    kind        text        NOT NULL DEFAULT '',
    device      text        NOT NULL DEFAULT '',
    -- new — ждёт звонка, callback — перезвонить, connected — подключён, rejected — отказ.
    status      text        NOT NULL DEFAULT 'new' CHECK (status IN ('new', 'callback', 'connected', 'rejected')),
    comment     text        NOT NULL DEFAULT '',
    reason      text        NOT NULL DEFAULT '',
    -- Сколько раз номер отправил форму повторно, пока заявка открыта.
    repeats     int         NOT NULL DEFAULT 0,
    network_id  uuid        REFERENCES networks (id) ON DELETE SET NULL,
    created_at  timestamptz NOT NULL DEFAULT now(),
    last_at     timestamptz NOT NULL DEFAULT now(),
    updated_at  timestamptz NOT NULL DEFAULT now(),
    updated_by  uuid        REFERENCES users (id) ON DELETE SET NULL
);
CREATE INDEX site_requests_status_idx ON site_requests (status, last_at DESC);
CREATE INDEX site_requests_phone_idx ON site_requests (phone, created_at DESC);

-- История заявки: отправка с сайта, повтор, смена результата, комментарий.
CREATE TABLE site_request_events (
    id          bigserial   PRIMARY KEY,
    request_id  uuid        NOT NULL REFERENCES site_requests (id) ON DELETE CASCADE,
    kind        text        NOT NULL,
    text        text        NOT NULL DEFAULT '',
    ip          text        NOT NULL DEFAULT '',
    actor_id    uuid        REFERENCES users (id) ON DELETE SET NULL,
    at          timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX site_request_events_request_idx ON site_request_events (request_id, at);
-- Предел заявок с одного IP.
CREATE INDEX site_request_events_ip_idx ON site_request_events (ip, at) WHERE kind IN ('created', 'repeat');
