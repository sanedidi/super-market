// Магазины → Заявки с сайта (Figma «Супер-админ · Заявки с сайта», ЗС1): кнопка
// «Do‘konni ulash» / «Подключить магазин» на super-market.uz открывает форму
// «имя + телефон». Супер-админ звонит и отмечает результат: «Перезвонить»,
// «Отказ» (с причиной) или «Подключить» — обычное создание сети, имя и телефон
// владельца уже из заявки. О новой заявке приходит сообщение в Telegram-бот.
import { useEffect, useState, type ReactNode } from 'react'
import { keepPreviousData, useQuery, useQueryClient } from '@tanstack/react-query'
import { Alert, App, Avatar, Button, Card, Empty, Flex, Form, Input, Modal, Segmented, Space, Spin, Tabs, Tag, Typography } from 'antd'
import { CheckCircleOutlined, CopyOutlined, PhoneOutlined, ShopOutlined, StopOutlined } from '@ant-design/icons'
import { LoadError, PageTitle, PhoneInput, api, dateTime, errorText, formatPhone, phoneRule } from '@sm/shared'
import { useUrlState } from '../hooks'
import { BusinessTypeCards, PlanField } from './Networks'
import { CredentialsModal, OwnerLoginFields, type Credentials } from './NetworkOwner'

type Status = 'new' | 'callback' | 'connected' | 'rejected'

interface SiteRequest {
  id: string
  name: string
  phone: string
  lang: 'uz' | 'ru'
  source: string
  source_name: string
  page: string
  kind: string
  device: string
  status: Status
  comment: string
  reason: string
  repeats: number
  earlier: number
  network_id: string | null
  network_name: string | null
  created_at: string
  last_at: string
  owner?: { network_id: string; network_name: string }
  events?: { kind: string; text: string; actor: string; at: string }[]
}

interface Counts {
  new: number
  callback: number
  connected: number
  rejected: number
  all: number
}

const statusTag: Record<Status, { color: string; label: string }> = {
  new: { color: 'red', label: 'Новая · ждёт звонка' },
  callback: { color: 'gold', label: 'Перезвонить' },
  connected: { color: 'green', label: 'Подключён' },
  rejected: { color: 'default', label: 'Отказ' },
}

const palette = [
  ['#fee4e2', '#b42318'],
  ['#d1e9ff', '#175cd3'],
  ['#fef0c7', '#b54708'],
  ['#d1fadf', '#027a48'],
  ['#ede9fe', '#6d28d9'],
]

function initials(name: string) {
  const w = name.trim().split(/\s+/).filter(Boolean)
  if (w.length === 0) return '?'
  return (w.length === 1 ? w[0].slice(0, 2) : w[0][0] + w[1][0]).toUpperCase()
}

function ReqAvatar({ name, size = 40 }: { name: string; size?: number }) {
  let h = 0
  for (const ch of name) h = (h * 31 + ch.charCodeAt(0)) | 0
  const [bg, fg] = palette[Math.abs(h) % palette.length]
  return (
    <Avatar shape="square" size={size} style={{ background: bg, color: fg, fontWeight: 800, borderRadius: 10, flex: 'none' }}>
      {initials(name)}
    </Avatar>
  )
}

/** «Сайт · UZ · первый экран». */
function where(r: SiteRequest) {
  return `Сайт · ${r.lang.toUpperCase()} · ${r.source_name}`
}

/** Новая заявка, которой больше 3 часов без звонка. */
function waitingHours(r: SiteRequest) {
  if (r.status !== 'new') return 0
  const h = Math.floor((Date.now() - new Date(r.last_at).getTime()) / 3600_000)
  return h >= 3 ? h : 0
}

function listTag(r: SiteRequest) {
  const h = waitingHours(r)
  if (h) return <Tag color="orange">{h} ч без звонка</Tag>
  if (r.status === 'new' && (r.repeats > 0 || r.earlier > 0)) return <Tag color="blue">Повтор · {r.repeats + r.earlier + 1}-я заявка</Tag>
  return <Tag color={statusTag[r.status].color}>{r.status === 'new' ? 'Новая' : statusTag[r.status].label}</Tag>
}

/** Значок у пункта меню: сколько заявок ждут звонка. */
export function SiteRequestsBadge() {
  const { data } = useQuery({
    queryKey: ['site-requests', 'badge'],
    queryFn: () => api.get<{ counts: Counts }>('/admin/site-requests', { status: 'new', limit: 1 }),
    refetchInterval: 60_000,
  })
  const n = data?.counts.new ?? 0
  if (!n) return null
  return (
    <span style={{ background: '#e11d2a', color: '#fff', borderRadius: 9, padding: '0 7px', fontSize: 11, fontWeight: 700, lineHeight: '17px', display: 'inline-block' }}>
      {n}
    </span>
  )
}

export function SiteRequests() {
  const [status = 'new', setStatus] = useUrlState('status', 'new')
  const [q, setQ] = useUrlState('q')
  const [search, setSearch] = useState(q ?? '')
  const [openId, setOpenId] = useUrlState('open')
  const list = useQuery({
    queryKey: ['site-requests', status, q],
    queryFn: () => api.get<{ items: SiteRequest[]; counts: Counts }>('/admin/site-requests', { status, q, limit: 100 }),
    placeholderData: keepPreviousData,
  })
  const items = list.data?.items ?? []
  const c = list.data?.counts
  useEffect(() => {
    if (!openId && items.length > 0) setOpenId(items[0].id)
  }, [openId, items, setOpenId])

  const tabs = [
    { key: 'new', label: `Новые · ${c?.new ?? 0}` },
    { key: 'callback', label: `Перезвонить · ${c?.callback ?? 0}` },
    { key: 'connected', label: `Подключены · ${c?.connected ?? 0}` },
    { key: 'rejected', label: `Отказ · ${c?.rejected ?? 0}` },
    { key: 'all', label: 'Все' },
  ]
  return (
    <>
      <PageTitle
        title={
          <Space>
            Заявки с сайта
            {(c?.new ?? 0) > 0 && <Tag color="red">{c?.new} новых</Tag>}
          </Space>
        }
      />
      <Typography.Paragraph type="secondary" style={{ marginTop: -8 }}>
        Владельцы магазинов оставляют имя и телефон на super-market.uz (кнопка «Do‘konni ulash» / «Подключить магазин»). Позвоните, отметьте
        результат и подключите магазин — данные из заявки переносятся в форму создания сети.
      </Typography.Paragraph>
      <Flex gap={24} align="flex-start" wrap>
        <Card style={{ flex: '1 1 520px', maxWidth: 640 }}>
          <Tabs
            activeKey={status}
            onChange={(k) => {
              setStatus(k)
              setOpenId(undefined)
            }}
            items={tabs}
          />
          <Input.Search
            placeholder="Поиск по имени или телефону"
            allowClear
            value={search}
            onChange={(e) => setSearch(e.target.value)}
            onSearch={(v) => {
              setQ(v.trim())
              setOpenId(undefined)
            }}
            style={{ marginBottom: 12 }}
          />
          {list.error ? (
            <LoadError error={list.error} retry={() => list.refetch()} />
          ) : list.isLoading ? (
            <Spin />
          ) : items.length === 0 ? (
            <Empty description={status === 'new' ? 'Новых заявок нет' : 'Заявок нет'} />
          ) : (
            <Flex vertical gap={8}>
              {items.map((r) => (
                <Card
                  key={r.id}
                  size="small"
                  hoverable
                  onClick={() => setOpenId(r.id)}
                  style={{ borderColor: r.id === openId ? '#e11d2a' : undefined, background: r.id === openId ? '#fef3f2' : undefined }}
                >
                  <Flex gap={12} align="center">
                    <ReqAvatar name={r.name} />
                    <div style={{ flex: 1, minWidth: 0 }}>
                      <Typography.Text strong>{r.name}</Typography.Text>
                      <div style={{ fontSize: 13 }}>{formatPhone(r.phone)}</div>
                      <Typography.Text type="secondary" style={{ fontSize: 12 }}>
                        {where(r)}
                      </Typography.Text>
                    </div>
                    <Flex vertical align="flex-end" gap={4}>
                      <Typography.Text type="secondary" style={{ fontSize: 12 }}>
                        {dateTime(r.last_at)}
                      </Typography.Text>
                      {listTag(r)}
                    </Flex>
                  </Flex>
                </Card>
              ))}
            </Flex>
          )}
          <Typography.Paragraph type="secondary" style={{ fontSize: 12, marginTop: 12, marginBottom: 0 }}>
            Новая заявка — сообщение в Telegram-бот супер-админам. Повторная отправка с того же номера попадает в ту же заявку («Повтор»); с
            одного номера — не чаще раза в 10 минут.
          </Typography.Paragraph>
        </Card>
        <div style={{ flex: '1 1 480px', maxWidth: 600 }}>
          {openId ? (
            <RequestCard key={openId} id={openId} />
          ) : (
            <Card>
              <Empty description="Выберите заявку" />
            </Card>
          )}
        </div>
      </Flex>
    </>
  )
}

function RequestCard({ id }: { id: string }) {
  const { message } = App.useApp()
  const qc = useQueryClient()
  const { data: r, error, isLoading, refetch } = useQuery({
    queryKey: ['site-request', id],
    queryFn: () => api.get<SiteRequest>(`/admin/site-requests/${id}`),
  })
  const [status, setStatus] = useState<Status>('new')
  const [comment, setComment] = useState('')
  const [reason, setReason] = useState('')
  const [busy, setBusy] = useState(false)
  const [connectOpen, setConnectOpen] = useState(false)

  useEffect(() => {
    if (!r) return
    setStatus(r.status)
    setComment(r.comment)
    setReason(r.reason)
  }, [r])

  if (error) return <LoadError error={error} retry={() => refetch()} />
  if (isLoading || !r) return <Card><Spin /></Card>

  const connected = r.status === 'connected'
  const dirty = status !== r.status || comment.trim() !== r.comment || (status === 'rejected' && reason.trim() !== r.reason)

  const save = async () => {
    if (status === 'rejected' && !reason.trim()) {
      message.warning('Напишите причину отказа')
      return
    }
    setBusy(true)
    try {
      await api.patch(`/admin/site-requests/${id}`, {
        status: status === r.status ? undefined : status,
        comment: comment.trim(),
        reason: status === 'rejected' ? reason.trim() : undefined,
      })
      message.success('Сохранено')
      await qc.invalidateQueries({ queryKey: ['site-requests'] })
      await refetch()
    } catch (e) {
      message.error(errorText(e))
    } finally {
      setBusy(false)
    }
  }

  const copy = () => {
    navigator.clipboard?.writeText(r.phone).then(() => message.success('Номер скопирован'), () => undefined)
  }

  return (
    <Card>
      <Flex gap={14} align="center" style={{ marginBottom: 16 }}>
        <ReqAvatar name={r.name} size={56} />
        <div>
          <Typography.Title level={4} style={{ margin: 0 }}>
            {r.name}
          </Typography.Title>
          <Typography.Text type="secondary" style={{ fontSize: 12 }}>
            Заявка с сайта · {dateTime(r.created_at)}
          </Typography.Text>
          <div>
            <Tag color={statusTag[r.status].color}>{statusTag[r.status].label}</Tag>
          </div>
        </div>
      </Flex>

      <Card size="small" style={{ background: '#f9fafb', marginBottom: 12 }}>
        <Flex gap={10} align="center" wrap>
          <div style={{ flex: 1, minWidth: 180 }}>
            <Typography.Text type="secondary" style={{ fontSize: 12 }}>
              Телефон
            </Typography.Text>
            <div style={{ fontSize: 20, fontWeight: 700 }}>{formatPhone(r.phone)}</div>
          </div>
          <Button icon={<CopyOutlined />} onClick={copy}>
            Копировать
          </Button>
          <Button type="primary" icon={<PhoneOutlined />} href={`tel:${r.phone}`}>
            Позвонить
          </Button>
        </Flex>
      </Card>

      <Flex vertical gap={6} style={{ fontSize: 13, marginBottom: 16 }}>
        <Row k="Откуда">
          super-market.uz · {r.lang === 'ru' ? 'русская' : 'узбекская'} версия · кнопка «{r.source_name}»
          {r.page && r.page !== '/' && r.page !== '/ru' ? ` · ${r.page}` : ''}
        </Row>
        {r.device && <Row k="Устройство">{r.device}</Row>}
        <Row k="Повторы">
          {r.repeats === 0 && r.earlier === 0
            ? 'Первая заявка с этого номера'
            : [r.repeats > 0 && `отправил форму ещё ${r.repeats} раз`, r.earlier > 0 && `раньше было заявок: ${r.earlier}`].filter(Boolean).join(' · ')}
        </Row>
        <Row k="В Super Market">
          {r.owner ? (
            <span style={{ color: '#b54708' }}>Уже владелец сети «{r.owner.network_name}»</span>
          ) : (
            <span style={{ color: '#027a48' }}>Номер не найден среди владельцев сетей</span>
          )}
        </Row>
      </Flex>

      {connected ? (
        <Alert
          type="success"
          showIcon
          style={{ marginBottom: 12 }}
          message={<>Подключён — сеть «{r.network_name ?? 'удалена'}»</>}
          description="Логин и временный пароль владельца выданы при создании сети."
        />
      ) : (
        <>
          <Typography.Text strong style={{ fontSize: 13 }}>
            Результат
          </Typography.Text>
          <Segmented
            block
            style={{ margin: '6px 0 12px' }}
            value={status}
            onChange={(v) => setStatus(v as Status)}
            options={[
              { value: 'new', label: 'Новая' },
              { value: 'callback', label: 'Перезвонить' },
              { value: 'rejected', label: 'Отказ' },
            ]}
          />
          {status === 'rejected' && (
            <Input
              placeholder="Причина отказа (видят только супер-админы)"
              value={reason}
              onChange={(e) => setReason(e.target.value)}
              maxLength={500}
              style={{ marginBottom: 12 }}
            />
          )}
        </>
      )}

      <Typography.Text strong style={{ fontSize: 13 }}>
        Комментарий (видят только супер-админы)
      </Typography.Text>
      <Input.TextArea
        style={{ margin: '6px 0 12px' }}
        rows={3}
        maxLength={1000}
        placeholder="Например: магазин у дома, 1 касса, перезвонить после 18:00"
        value={comment}
        onChange={(e) => setComment(e.target.value)}
      />

      <Flex vertical gap={10}>
        {!connected && (
          <Button type="primary" size="large" icon={<ShopOutlined />} onClick={() => setConnectOpen(true)} block>
            Подключить — создать сеть с именем и телефоном из заявки
          </Button>
        )}
        <Button size="large" icon={status === 'rejected' && status !== r.status ? <StopOutlined /> : undefined} danger={status === 'rejected' && status !== r.status} disabled={!dirty} loading={busy} onClick={save} block>
          {status === 'rejected' && status !== r.status ? 'Сохранить отказ' : 'Сохранить'}
        </Button>
      </Flex>

      {(r.events ?? []).length > 0 && (
        <div style={{ marginTop: 16, paddingTop: 12, borderTop: '1px solid #eaecf0' }}>
          <Typography.Text strong style={{ fontSize: 13 }}>
            История
          </Typography.Text>
          {(r.events ?? []).map((e, i) => (
            <Flex key={i} gap={10} style={{ fontSize: 12, marginTop: 6 }}>
              <span style={{ color: '#667085', whiteSpace: 'nowrap' }}>{dateTime(e.at)}</span>
              <span>
                {e.text}
                {e.actor && <span style={{ color: '#667085' }}> · {e.actor}</span>}
              </span>
            </Flex>
          ))}
        </div>
      )}

      <ConnectModal request={connectOpen ? r : null} onClose={() => setConnectOpen(false)} onDone={() => refetch()} />
    </Card>
  )
}

function Row({ k, children }: { k: string; children: ReactNode }) {
  return (
    <Flex gap={12}>
      <span style={{ width: 120, flex: 'none', color: '#667085' }}>{k}</span>
      <span style={{ fontWeight: 500 }}>{children}</span>
    </Flex>
  )
}

interface ConnectForm {
  name: string
  kind: 'single' | 'chain'
  business_type: string
  owner_name: string
  owner_phone: string
  owner_login: string
  owner_password: string
  plan_key?: string
}

/** «Подключить»: обычное создание сети, имя и телефон владельца — из заявки. */
function ConnectModal({ request, onClose, onDone }: { request: SiteRequest | null; onClose: () => void; onDone: () => void }) {
  const { message } = App.useApp()
  const qc = useQueryClient()
  const [form] = Form.useForm<ConnectForm>()
  const [busy, setBusy] = useState(false)
  const [creds, setCreds] = useState<Credentials | null>(null)

  const submit = async () => {
    if (!request) return
    const v = await form.validateFields()
    setBusy(true)
    try {
      await api.post(`/admin/site-requests/${request.id}/connect`, v)
      message.success('Магазин подключён')
      await qc.invalidateQueries({ queryKey: ['site-requests'] })
      await qc.invalidateQueries({ queryKey: ['/admin/networks'] })
      onDone()
      onClose()
      setCreds({ title: `Магазин «${v.name}» подключён`, login: v.owner_login.trim().toLowerCase(), password: v.owner_password })
    } catch (e) {
      message.error(errorText(e))
    } finally {
      setBusy(false)
    }
  }

  return (
    <>
      <Modal
        title="Подключить магазин"
        open={!!request}
        onCancel={onClose}
        width={640}
        okText="Создать сеть и подключить"
        okButtonProps={{ icon: <CheckCircleOutlined />, loading: busy }}
        onOk={submit}
        destroyOnClose
      >
        <Typography.Paragraph type="secondary">Новая сеть · владелец и телефон взяты из заявки с сайта</Typography.Paragraph>
        {request?.owner && (
          <Alert
            type="warning"
            showIcon
            style={{ marginBottom: 12 }}
            message={`Этот номер уже владелец сети «${request.owner.network_name}»`}
            description="Проверьте, не дубль ли это. Второй магазин владельца лучше добавить в его сеть."
          />
        )}
        <Form
          form={form}
          layout="vertical"
          preserve={false}
          initialValues={request ? { owner_name: request.name, owner_phone: request.phone, kind: 'single', business_type: 'store' } : undefined}
        >
          <Form.Item name="name" label="Название магазина" rules={[{ required: true, message: 'Название магазина' }]}>
            <Input placeholder="Как называется магазин" />
          </Form.Item>
          <Form.Item name="kind" label="Вид">
            <Segmented block options={[{ value: 'single', label: 'Одиночный магазин' }, { value: 'chain', label: 'Сеть магазинов' }]} />
          </Form.Item>
          <Form.Item name="business_type" label="Тип бизнеса">
            <BusinessTypeCards />
          </Form.Item>
          <Flex gap={12}>
            <Form.Item name="owner_name" label="Имя владельца" rules={[{ required: true }]} style={{ flex: 1 }}>
              <Input />
            </Form.Item>
            <Form.Item name="owner_phone" label="Телефон владельца" rules={[phoneRule(true)]} style={{ flex: 1 }}>
              <PhoneInput />
            </Form.Item>
          </Flex>
          <PlanField />
          <OwnerLoginFields />
        </Form>
      </Modal>
      <CredentialsModal value={creds} onClose={() => setCreds(null)} />
    </>
  )
}
