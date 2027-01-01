import { useCallback, useEffect, useMemo, useRef, useState } from 'react'
import { useNavigate, useParams, useSearch } from '@tanstack/react-router'
import { useInfiniteQuery, useQuery, useQueryClient } from '@tanstack/react-query'
import { Alert, Badge, Button, Empty, Grid, Result, Segmented, Skeleton, Tabs, theme, Typography } from 'antd'
import { EditOutlined, ReloadOutlined } from '@ant-design/icons'
import { useLingui } from '@lingui/react/macro'

import { useAuth, useWorkspacePermissions } from '../contexts/AuthContext'
import {
  mailErrorKind,
  mailService,
  type MailDraft,
  type MailMessage,
  type MailSummary,
  type MailStreamEvent
} from '../services/api/veridian_mail'
import { useMailEvents } from '../components/mail/veridian_mail_hooks'
import { VeridianMailFilters } from '../components/mail/veridian_mail_filters'
import { MAIL_TIMEZONE, useMailLabels } from '../components/mail/veridian_mail_labels'
import { VeridianMailList } from '../components/mail/veridian_mail_list'
import { VeridianMailCompose } from '../components/mail/veridian_mail_compose'
import { VeridianMailMessageView } from '../components/mail/veridian_mail_message_view'
import { mailKeys, useMailboxes } from '../components/mail/veridian_mail_queries'
import { VeridianMailTimeline } from '../components/mail/veridian_mail_timeline'
// === Veridian patch === dossier « Brouillons » (fiche 84) : liste, fiche et envoi d'un brouillon.
import { VeridianDraftList } from '../components/mail/veridian_draft_list'
import { VeridianDraftView } from '../components/mail/veridian_draft_view'
import { useDrafts } from '../components/mail/veridian_draft_queries'
// === Veridian patch === dossier « À recontacter » (fiche 132) : liste, compteur, remise dans une séquence.
import { VeridianRecontactList } from '../components/mail/veridian_recontact_list'
import { useRecontactCompte } from '../components/mail/veridian_recontact_queries'
import { isUnread, useUnreadTitle } from '../components/sending_profiles/veridian_inbox_reading'
import type { InboxReading } from '../services/api/veridian_email_profiles'
import {
  DEFAULT_PERIMETRE,
  DEFAULT_STATE,
  DEFAULT_VUE,
  handledParam,
  interestListParams,
  scopeParam,
  vueListParams,
  type InboxSearch,
  type NatureFilter,
  type PerimetreFilter,
  type StateFilter,
  type VueFilter
} from '../components/mail/veridian_mail_rules'

const { Text, Title } = Typography

const PAGE_SIZE = 30

// « Boîte de réception » : tous les mails envoyés et reçus, lus en entier dans leur fil, comme
// dans un client IMAP. Liste à gauche (filtres, pagination par curseur), fiche à droite ; sur
// mobile la liste puis la fiche en plein écran. URL partageable (?message=ID&boite=...).
export function InboxPage() {
  const { t } = useLingui()
  const { token } = theme.useToken()
  const screens = Grid.useBreakpoint()
  const isMobile = !screens.md
  const { workspaceId } = useParams({ strict: false }) as { workspaceId?: string }
  const search = useSearch({ strict: false }) as InboxSearch
  const navigate = useNavigate()
  const queryClient = useQueryClient()
  const { workspaces } = useAuth()
  const { permissions, loading: loadingPermissions } = useWorkspacePermissions(workspaceId ?? '')
  const { errorText } = useMailLabels()
  const unreadTitle = useUnreadTitle()
  const [writing, setWriting] = useState(false)
  // === Veridian patch === dossier affiché à gauche : la boîte (messages) ou les brouillons. Le brouillon ouvert
  // est gardé en entier : il reste affiché après son envoi, même une fois retiré de la liste.
  const [dossier, setDossier] = useState<'boite' | 'brouillons' | 'recontacter'>('boite')
  const [draftSel, setDraftSel] = useState<MailDraft>()
  const canRead = !!(permissions?.message_history?.read || permissions?.message_history?.write)
  const timezone = workspaces?.find((w) => w.id === workspaceId)?.settings?.timezone || MAIL_TIMEZONE

  // Vue par défaut « Réponses » ; la nature, le traitement, le périmètre, les refus et le tri sont repliés (Plus de filtres).
  const vue: VueFilter = search.vue ?? DEFAULT_VUE
  const nature: NatureFilter | undefined = search.nature
  const refus = !!search.refus
  const etat: StateFilter = search.etat ?? DEFAULT_STATE
  const q = search.q ?? ''
  const boite = search.boite
  const tri: 'interet' | 'date' = search.tri ?? 'date'
  const auto = !!search.auto
  const min = search.min
  const listeVue = vueListParams(vue, nature, refus, auto)
  const chauds = listeVue.chauds || !!search.chauds
  const perimetre: PerimetreFilter = search.perimetre ?? DEFAULT_PERIMETRE
  const ws = workspaceId ?? ''

  const setSearch = useCallback(
    (patch: Partial<InboxSearch>, replace = false) => {
      void navigate({
        search: ((prev: Record<string, unknown>) => ({ ...prev, ...patch })) as never,
        replace
      })
    },
    [navigate]
  )

  const mailboxesQuery = useMailboxes(workspaceId, canRead)
  // === Veridian patch === brouillons de l'espace ; la liste suit le filtre de boîte (profil d'envoi).
  const draftsQuery = useDrafts(workspaceId, canRead)
  const boiteProfile = mailboxesQuery.data?.find((m) => m.id === boite)?.profile_id
  const drafts = (draftsQuery.data ?? []).filter((d) => !boiteProfile || d.profile_id === boiteProfile)
  // === Veridian patch === compteur du dossier « À recontacter » (dates arrivées + « plus tard »)
  const recontactCompte = useRecontactCompte(workspaceId, canRead)
  const aRecontacter = recontactCompte.data ? recontactCompte.data.dues + recontactCompte.data.sans_date : undefined
  const filters = useMemo(() => ({ boite, vue, nature, refus, auto, min, etat, q, tri, chauds, perimetre }), [boite, vue, nature, refus, auto, min, etat, q, tri, chauds, perimetre])

  const listQuery = useInfiniteQuery({
    queryKey: mailKeys.list(ws, filters),
    enabled: !!workspaceId && canRead,
    initialPageParam: '',
    retry: false,
    queryFn: ({ pageParam }) =>
      mailService.list({
        workspace_id: ws,
        mailbox: boite,
        kind: listeVue.kind,
        handled: handledParam(etat),
        q: q || undefined,
        ...interestListParams({ tri, chauds, excludeLabels: listeVue.excludeLabels, min }),
        scope: scopeParam(perimetre),
        limit: PAGE_SIZE,
        cursor: pageParam || undefined
      }),
    getNextPageParam: (last) => last.next_cursor || undefined
  })
  const items: MailSummary[] = useMemo(() => listQuery.data?.pages.flatMap((p) => p.messages) ?? [], [listQuery.data])

  // Bureau : sans message choisi on affiche le premier de la liste (sans toucher à l'URL).
  const selectedId = search.message ?? (isMobile ? undefined : items[0]?.id)

  const messageQuery = useQuery({
    queryKey: mailKeys.message(ws, selectedId ?? ''),
    queryFn: () => mailService.get(ws, selectedId as string),
    enabled: !!workspaceId && canRead && !!selectedId,
    retry: false
  })
  const message = messageQuery.data
  const threadQuery = useQuery({
    queryKey: mailKeys.thread(ws, message?.thread_id ?? ''),
    queryFn: () => mailService.thread(ws, message?.thread_id as string),
    enabled: !!workspaceId && canRead && !!message?.thread_id,
    retry: false
  })

  // --- mises à jour : le message, sa ligne de liste et les compteurs restent d'accord
  const [busyId, setBusyId] = useState<string>()
  const applyUpdate = useCallback(
    (m: MailMessage) => {
      queryClient.setQueryData(mailKeys.message(ws, m.id), m)
      queryClient.setQueriesData<{ pages: Array<{ messages: MailSummary[]; next_cursor: string }>; pageParams: unknown[] }>(
        { queryKey: mailKeys.lists(ws) },
        (old) =>
          old && {
            ...old,
            pages: old.pages.map((p) => ({
              ...p,
              messages: p.messages.map((s) => (s.id === m.id ? { ...s, handled_at: m.handled_at, handled_by: m.handled_by, labels: m.labels } : s))
            }))
          }
      )
      void queryClient.invalidateQueries({ queryKey: mailKeys.mailboxes(ws) })
      void queryClient.invalidateQueries({ queryKey: mailKeys.lastReply(ws) })
      if (m.thread_id) void queryClient.invalidateQueries({ queryKey: mailKeys.thread(ws, m.thread_id) })
    },
    [queryClient, ws]
  )

  const toggleHandled = useCallback(
    async (item: MailSummary) => {
      setBusyId(item.id)
      try {
        applyUpdate(await mailService.update(ws, item.id, { handled: !item.handled_at }))
      } catch {
        void queryClient.invalidateQueries({ queryKey: mailKeys.lists(ws) })
      } finally {
        setBusyId(undefined)
      }
    },
    [applyUpdate, queryClient, ws]
  )

  // --- flux d'événements : un nouveau mail rafraîchit la liste, les compteurs et le fil ouvert
  const threadOpen = message?.thread_id
  const onEvent = useCallback(
    (e: MailStreamEvent) => {
      void queryClient.invalidateQueries({ queryKey: mailKeys.lists(ws) })
      void queryClient.invalidateQueries({ queryKey: mailKeys.mailboxes(ws) })
      void queryClient.invalidateQueries({ queryKey: mailKeys.lastReply(ws) })
      if (threadOpen && e.summary.thread_id === threadOpen) void queryClient.invalidateQueries({ queryKey: mailKeys.thread(ws, threadOpen) })
    },
    [queryClient, ws, threadOpen]
  )
  const streamState = useMailEvents(workspaceId, onEvent, canRead)

  // --- navigation au clavier : j / k dans la liste, Échap pour revenir (mobile)
  const itemsRef = useRef(items)
  useEffect(() => {
    itemsRef.current = items
  }, [items])
  useEffect(() => {
    const onKey = (e: KeyboardEvent) => {
      const target = e.target as HTMLElement | null
      if (!target || e.metaKey || e.ctrlKey || e.altKey) return
      const tag = target.tagName
      if (tag === 'INPUT' || tag === 'TEXTAREA' || tag === 'SELECT' || target.isContentEditable) return
      if (e.key !== 'j' && e.key !== 'k') return
      if (dossier !== 'boite') return // === Veridian patch === j/k ne parcourent que les messages
      const list = itemsRef.current
      if (list.length === 0) return
      const idx = list.findIndex((m) => m.id === selectedId)
      const next = e.key === 'j' ? Math.min(list.length - 1, idx + 1) : Math.max(0, idx < 0 ? 0 : idx - 1)
      if (list[next] && list[next].id !== selectedId) {
        e.preventDefault()
        setSearch({ message: list[next].id }, true)
      }
    }
    window.addEventListener('keydown', onKey)
    return () => window.removeEventListener('keydown', onKey)
  }, [selectedId, setSearch, dossier])

  const [panel, setPanel] = useState<'message' | 'conversation'>(search.onglet ?? 'message')
  const activePanel = search.onglet ?? panel

  if (!workspaceId) return <div>{t`Loading...`}</div>
  if (loadingPermissions) return <Skeleton active />
  if (!canRead) {
    return <Result status="403" title={t`Access denied`} subTitle={t`You need read access to the sending log to open the inbox.`} />
  }

  const filtered = vue !== DEFAULT_VUE || !!nature || etat !== DEFAULT_STATE || !!q || !!boite || !!search.tri || refus || auto || !!min || perimetre !== DEFAULT_PERIMETRE
  const resetFilters = () =>
    setSearch({ vue: undefined, nature: undefined, etat: undefined, q: undefined, boite: undefined, message: undefined, tri: undefined, refus: undefined, auto: undefined, min: undefined, chauds: undefined, perimetre: undefined })
  const mailboxes = mailboxesQuery.data ?? []
  // Deux profils peuvent partager une boîte : une seule alerte par boîte lue.
  const unread = mailboxes.filter((m, i) => isUnread(m.reading) && mailboxes.findIndex((o) => o.integration_id === m.integration_id) === i)
  // === Veridian patch === en mode brouillons, la liste et la fiche suivent le brouillon choisi (mobile compris)
  const draftMode = dossier === 'brouillons'
  // === Veridian patch === « À recontacter » occupe toute la largeur : pas de fiche à droite
  const recontactMode = dossier === 'recontacter'
  const showDetail = recontactMode ? false : draftMode ? !!draftSel : !!selectedId && (!isMobile || !!search.message)
  const showList = recontactMode ? true : draftMode ? !isMobile || !draftSel : !isMobile || !search.message

  const threadBlock = threadQuery.data && (
    <VeridianMailTimeline
      key={`${threadQuery.data.thread_id}-${activePanel}`}
      workspaceId={workspaceId}
      thread={threadQuery.data}
      currentId={message?.id}
      timezone={timezone}
      expandCurrent={activePanel === 'conversation'}
      onOpen={(id) => setSearch({ message: id, onglet: 'message' })}
    />
  )

  // === Veridian patch === fiche d'un brouillon (dossier Brouillons)
  const draftDetail = draftSel ? (
    <VeridianDraftView
      key={draftSel.id}
      workspaceId={workspaceId}
      draft={draftSel}
      mailboxes={mailboxes}
      timezone={timezone}
      onBack={isMobile ? () => setDraftSel(undefined) : undefined}
      onDeleted={() => setDraftSel(undefined)}
    />
  ) : (
    <div style={{ padding: 48 }}>
      <Empty image={Empty.PRESENTED_IMAGE_SIMPLE} description={t`Choose a draft to read it.`} />
    </div>
  )

  const messageDetail = (() => {
    if (!selectedId) {
      return (
        <div style={{ padding: 48 }}>
          <Empty image={Empty.PRESENTED_IMAGE_SIMPLE} description={t`Choose a message to read it in full.`}>
            <Text type="secondary">{t`Keyboard: j and k move through the list.`}</Text>
          </Empty>
        </div>
      )
    }
    if (messageQuery.isLoading) return <Skeleton active paragraph={{ rows: 10 }} style={{ padding: 24 }} />
    if (messageQuery.isError || !message) {
      const text = errorText(mailErrorKind(messageQuery.error))
      return (
        <Result
          status={mailErrorKind(messageQuery.error) === 'not_found' ? '404' : 'warning'}
          title={text.title}
          subTitle={text.hint}
          extra={[
            <Button key="retry" type="primary" icon={<ReloadOutlined />} onClick={() => void messageQuery.refetch()}>
              {t`Retry`}
            </Button>,
            isMobile && (
              <Button key="back" onClick={() => setSearch({ message: undefined })}>
                {t`Back to the list`}
              </Button>
            )
          ]}
        />
      )
    }
    const conversationCount = threadQuery.data?.message_count ?? 1
    return (
      <Tabs
        destroyInactiveTabPane
        activeKey={activePanel}
        onChange={(k) => {
          setPanel(k as 'message' | 'conversation')
          setSearch({ onglet: k === 'conversation' ? 'conversation' : undefined }, true)
        }}
        tabBarStyle={{ padding: '0 20px', margin: 0 }}
        items={[
          {
            key: 'message',
            label: t`Message`,
            children: (
              <div style={{ padding: isMobile ? 12 : 20 }}>
                <VeridianMailMessageView
                  workspaceId={workspaceId}
                  message={message}
                  mailboxes={mailboxes}
                  timezone={timezone}
                  droits={{ ecrire: !!permissions?.message_history?.write, automations: !!permissions?.automations?.write }}
                  onChange={applyUpdate}
                  onReplySent={() => {
                    void queryClient.invalidateQueries({ queryKey: mailKeys.thread(ws, message.thread_id) })
                  }}
                  onBack={isMobile ? () => setSearch({ message: undefined, onglet: undefined }) : undefined}
                  footer={
                    threadQuery.data && threadQuery.data.message_count > 1 ? (
                      <section aria-label={t`In this conversation`}>
                        <Title level={5} style={{ margin: '4px 0 12px' }}>
                          {t`In this conversation`}
                        </Title>
                        {threadBlock}
                      </section>
                    ) : null
                  }
                />
              </div>
            )
          },
          {
            key: 'conversation',
            label: conversationCount > 1 ? t`Conversation (${conversationCount})` : t`Conversation`,
            children: (
              <div style={{ padding: isMobile ? 12 : 20 }}>
                {threadQuery.isLoading && <Skeleton active paragraph={{ rows: 6 }} />}
                {threadQuery.isError && (
                  <Alert
                    type="warning"
                    showIcon
                    message={errorText(mailErrorKind(threadQuery.error)).title}
                    action={
                      <Button size="small" onClick={() => void threadQuery.refetch()}>
                        {t`Retry`}
                      </Button>
                    }
                  />
                )}
                {threadBlock}
              </div>
            )
          }
        ]}
      />
    )
  })()

  return (
    <div
      data-testid="inbox-page"
      style={{
        display: 'flex',
        height: isMobile ? 'auto' : 'calc(100vh - 64px - 48px - 8px)',
        minHeight: isMobile ? 'calc(100vh - 140px)' : 560,
        border: `1px solid ${token.colorBorderSecondary}`,
        borderRadius: 10,
        background: token.colorBgContainer,
        overflow: 'hidden'
      }}
    >
      <VeridianMailCompose
        workspaceId={workspaceId}
        to={search.ecrire ?? (writing ? '' : undefined)}
        mailboxes={mailboxes}
        onClose={() => {
          setWriting(false)
          if (search.ecrire) setSearch({ ecrire: undefined }, true)
        }}
        onSent={() => void queryClient.invalidateQueries({ queryKey: mailKeys.all(workspaceId) })}
      />
      {showList && (
        <aside
          aria-label={t`Message list`}
          style={{
            flex: isMobile || recontactMode ? '1 1 100%' : '0 0 clamp(340px, 34%, 440px)',
            minWidth: 0,
            display: 'flex',
            flexDirection: 'column',
            borderRight: isMobile ? 'none' : `1px solid ${token.colorBorderSecondary}`
          }}
        >
          <div style={{ padding: 14, borderBottom: `1px solid ${token.colorBorderSecondary}` }}>
            <div style={{ display: 'flex', alignItems: 'center', justifyContent: 'space-between', marginBottom: 10 }}>
              <Title level={4} style={{ margin: 0 }}>
                {t`Inbox`}
              </Title>
              <span style={{ display: 'inline-flex', alignItems: 'center', gap: 8 }}>
                {streamState === 'retry' && (
                  <Text type="secondary" style={{ fontSize: 12 }} data-testid="stream-retry">
                    {t`Live updates paused, reconnecting…`}
                  </Text>
                )}
                {mailboxes.some((m) => m.profile_id) && (
                  <Button type="primary" size="small" icon={<EditOutlined aria-hidden />} onClick={() => setWriting(true)}>
                    {t`New message`}
                  </Button>
                )}
                <Button
                  type="text"
                  size="small"
                  icon={<ReloadOutlined />}
                  aria-label={t`Refresh the list`}
                  onClick={() => {
                    void listQuery.refetch()
                    void mailboxesQuery.refetch()
                  }}
                />
              </span>
            </div>
            {/* === Veridian patch === une boîte qui ne se lit plus le dit ici, là où ses réponses manquent (fiche 123) */}
            {unread.map((m) => (
              <Alert
                key={m.integration_id}
                type="error"
                showIcon
                data-testid="inbox-unread"
                style={{ marginBottom: 10 }}
                message={unreadTitle(m.address, m.reading as InboxReading)}
                description={t`New replies are not shown.`}
                action={
                  <Button size="small" onClick={() => void navigate({ to: '/console/workspace/$workspaceId/sending-profiles', params: { workspaceId } })}>
                    {t`Repair`}
                  </Button>
                }
              />
            ))}
            {/* === Veridian patch === sélecteur de dossier : boîte ou brouillons (fiche 84) */}
            <Segmented
              block
              size="small"
              aria-label={t`Folder`}
              data-testid="inbox-folder"
              value={dossier}
              onChange={(v) => {
                setDossier(v as 'boite' | 'brouillons' | 'recontacter')
                setDraftSel(undefined)
              }}
              style={{ marginBottom: 10 }}
              options={[
                { label: t`Messages`, value: 'boite' },
                { label: t`Drafts (${drafts.length})`, value: 'brouillons' },
                {
                  label: (
                    <span style={{ display: 'inline-flex', alignItems: 'center', gap: 6 }}>
                      {t`To recontact`}
                      {aRecontacter !== undefined && aRecontacter > 0 && <Badge count={aRecontacter} size="small" />}
                    </span>
                  ),
                  value: 'recontacter'
                }
              ]}
            />
            {dossier === 'boite' && (
              <VeridianMailFilters
                mailboxes={mailboxes}
                boite={boite}
                onBoite={(id) => setSearch({ boite: id, message: undefined })}
                vue={vue}
                onVue={(v) => setSearch({ vue: v === DEFAULT_VUE ? undefined : v, chauds: undefined, message: undefined })}
                q={q}
                onQuery={(value) => setSearch({ q: value || undefined, message: undefined }, true)}
                nature={nature}
                onNature={(n) => setSearch({ nature: n, message: undefined })}
                etat={etat}
                onEtat={(e) => setSearch({ etat: e === DEFAULT_STATE ? undefined : e, message: undefined })}
                perimetre={perimetre}
                onPerimetre={(p) => setSearch({ perimetre: p === DEFAULT_PERIMETRE ? undefined : p, message: undefined })}
                refus={refus}
                onRefus={(v) => setSearch({ refus: v ? true : undefined, message: undefined })}
                auto={auto}
                onAuto={(v) => setSearch({ auto: v ? true : undefined, message: undefined })}
                min={min}
                onMin={(v) => setSearch({ min: v, message: undefined })}
                tri={tri}
                onTri={(v) => setSearch({ tri: v === 'date' ? undefined : 'interet', message: undefined })}
              />
            )}
          </div>
          <div style={{ flex: 1, overflowY: isMobile ? 'visible' : 'auto' }}>
            {dossier === 'recontacter' ? (
              <VeridianRecontactList
                workspaceId={ws}
                timezone={timezone}
                droitAutomations={!!permissions?.automations?.write}
                onEcrire={(email) => setSearch({ ecrire: email }, false)}
              />
            ) : dossier === 'boite' ? (
              <VeridianMailList
                items={items}
                selectedId={selectedId}
                loading={listQuery.isLoading}
                error={listQuery.error}
                hasMore={!!listQuery.hasNextPage}
                loadingMore={listQuery.isFetchingNextPage}
                filtered={filtered}
                timezone={timezone}
                busyId={busyId}
                onSelect={(id) => setSearch({ message: id, onglet: undefined })}
                onToggleHandled={(item) => void toggleHandled(item)}
                onLoadMore={() => void (listQuery.error ? listQuery.refetch() : listQuery.fetchNextPage())}
                onRetry={() => void listQuery.refetch()}
                onResetFilters={resetFilters}
              />
            ) : (
              <VeridianDraftList
                drafts={drafts}
                selectedId={draftSel?.id}
                loading={draftsQuery.isLoading}
                error={draftsQuery.error}
                timezone={timezone}
                onSelect={(id) => setDraftSel(drafts.find((d) => d.id === id))}
                onRetry={() => void draftsQuery.refetch()}
              />
            )}
          </div>
        </aside>
      )}
      {showDetail && (
        <main aria-label={t`Message`} style={{ flex: 1, minWidth: 0, overflowY: isMobile ? 'visible' : 'auto' }}>
          {draftMode ? draftDetail : messageDetail}
        </main>
      )}
    </div>
  )
}
