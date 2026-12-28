import { veridianInboxMenuItem } from '../components/mail/veridian_mail_menu_item'
import { Layout, Menu, Select, Space, Button, Dropdown, message, Avatar, Grid, Drawer, ConfigProvider } from 'antd'
import { Outlet, Link, useParams, useMatches, useNavigate } from '@tanstack/react-router'
import { FontAwesomeIcon } from '@fortawesome/react-fontawesome'
import { useLingui } from '@lingui/react/macro'
import md5 from 'blueimp-md5'
import {
  faPaperPlane,
  faFileLines,
  faQuestionCircle
} from '@fortawesome/free-regular-svg-icons'
import {
  faPlus,
  faPowerOff,
  faTerminal,
  faBarsStaggered,
  faAngleLeft,
  faAngleRight
} from '@fortawesome/free-solid-svg-icons'
import { useAuth } from '../contexts/AuthContext'
import { LanguageSwitcher } from '../components/LanguageSwitcher'
import { Workspace, UserPermissions } from '../services/api/types'
import { ContactsCsvUploadProvider } from '../components/contacts/ContactsCsvUploadProvider'
import { useState, useEffect } from 'react'
import { FileManagerProvider } from '../components/file_manager/context'
import { FileManagerSettings } from '../components/file_manager/interfaces'
import { workspaceService } from '../services/api/workspace'
import { isRootUser } from '../services/api/auth'
import {
  FolderOpenOutlined,
  LineChartOutlined,
  SettingOutlined,
  DownOutlined,
  MenuOutlined,
  MailOutlined,
  GlobalOutlined,
  InboxOutlined,
  AuditOutlined
} from '@ant-design/icons'
// === Veridian patch === co-brand léger (header link, footer) + bandeau
// soft-delete. Composants event-driven / query-driven, dégradent
// silencieusement en mode self-hosted.
import { VeridianBrandProvider } from '../components/veridian_organisation'
import { VeridianBrandHeaderLink } from '../components/veridian_brand_header_link'
import { VeridianMonIA } from '../components/veridian_mon_ia'
import { VeridianBrandFooter } from '../components/veridian_brand_footer'
import { VeridianSoftDeleteBanner } from '../components/veridian_soft_delete_banner'
import { VeridianSendingSetup } from '../components/sending_profiles/veridian_sending_setup'
import { VeridianLogo } from '../components/veridian_logo'
import { useVeridianSpaceAccess, VeridianSpaceDenied } from '../components/veridian_space_denied'
import { useVeridianDocumentTitle, useVeridianAccessibleNames } from '../components/veridian_a11y'
import {
  SIDEBAR_GROUP_KEYS,
  selectedSidebarKey,
  type SidebarSearch
} from './veridian_sidebar_model'
import { rememberSpace } from '../utils/veridian_last_space'

const { Content, Sider, Header } = Layout

// Helper function to generate Gravatar URL from email
const getGravatarUrl = (email: string | undefined, size: number = 32): string => {
  if (!email) return ''
  const hash = md5(email.trim().toLowerCase())
  return `https://www.gravatar.com/avatar/${hash}?s=${size}&d=identicon`
}

export function WorkspaceLayout() {
  const { t } = useLingui()
  const { workspaceId } = useParams({ from: '/console/workspace/$workspaceId' })
  const { workspaces, user, refreshWorkspaces } = useAuth()
  // Nom poussé par le Hub (users.name, CONTRAT-HUB §3.8), rendu par /api/user.me quand il est posé (25/12/2026) ; le
  // type du contexte ne le porte pas, il est lu ici seulement. Vide : l'adresse s'affiche.
  const userName = ((user as { name?: string } | null)?.name ?? '').trim()
  const navigate = useNavigate()
  const spaceAccess = useVeridianSpaceAccess(workspaceId, workspaces, user?.id)
  const [collapsed, setCollapsed] = useState(false)
  const [userPermissions, setUserPermissions] = useState<UserPermissions | null>(null)
  const [loadingPermissions, setLoadingPermissions] = useState(true)
  // === Veridian patch — responsive layout (Lot 1 mobile, 2026-05-25) ===
  // `screens.md` = ≥768px (desktop/tablette paysage), `screens.sm` = ≥576px.
  // Sous md : Sider remplacé par Drawer + bouton hamburger dans le Header.
  // Sous sm : actions Header (Help, Language) compactées dans le menu Avatar.
  const screens = Grid.useBreakpoint()
  const isMobile = !screens.md
  // Topbar compacte sous lg (992px) : avec la sidebar de 250px il ne reste que 570 a 740px
  // d en-tete, Help + langue + utilisateur n y tiennent pas (ils passent dans le menu Avatar).
  const isCompactTopbar = !screens.lg
  const [drawerOpen, setDrawerOpen] = useState(false)
  // Écran court (1366x768, 1280x720) : à 40 px par entrée, les 13 entrées ne tiennent pas
  // sous le logo et le pied, et Réglages restait caché (mesuré en prod). Sous 800 px de
  // haut, entrées à 32 px : le menu tient sans défilement.
  const [shortScreen, setShortScreen] = useState(() => window.innerHeight < 800)
  useEffect(() => {
    const onResize = () => setShortScreen(window.innerHeight < 800)
    window.addEventListener('resize', onResize)
    return () => window.removeEventListener('resize', onResize)
  }, [])

  // Use useMatches to determine the current route path
  const matches = useMatches()
  const currentPath = matches[matches.length - 1]?.pathname || ''
  const isSettingsPage = currentPath.includes('/settings')
  useVeridianDocumentTitle(currentPath)
  useVeridianAccessibleNames()

  useEffect(() => {
    if (workspaces.some((w) => w.id === workspaceId)) rememberSpace(user?.id, workspaceId)
  }, [user?.id, workspaceId, workspaces])

  // Fetch user permissions for the current workspace
  useEffect(() => {
    const fetchUserPermissions = async () => {
      if (!user || !workspaceId) {
        setLoadingPermissions(false)
        return
      }

      // If user is root, they have full permissions
      if (isRootUser(user.email)) {
        setUserPermissions({
          contacts: { read: true, write: true },
          lists: { read: true, write: true },
          templates: { read: true, write: true },
          broadcasts: { read: true, write: true },
          transactional: { read: true, write: true },
          workspace: { read: true, write: true },
          message_history: { read: true, write: true },
          blog: { read: true, write: true },
          automations: { read: true, write: true }
        })
        setLoadingPermissions(false)
        return
      }

      try {
        const response = await workspaceService.getMembers(workspaceId)
        const currentUserMember = response.members.find((member) => member.user_id === user.id)

        if (currentUserMember) {
          setUserPermissions(currentUserMember.permissions)
        } else {
          // User is not a member of this workspace, set empty permissions
          setUserPermissions({
            contacts: { read: false, write: false },
            lists: { read: false, write: false },
            templates: { read: false, write: false },
            broadcasts: { read: false, write: false },
            transactional: { read: false, write: false },
            workspace: { read: false, write: false },
            message_history: { read: false, write: false },
            blog: { read: false, write: false },
            automations: { read: false, write: false }
          })
        }
      } catch (error) {
        console.error('Failed to fetch user permissions', error)
        // On error, assume no permissions
        setUserPermissions({
          contacts: { read: false, write: false },
          lists: { read: false, write: false },
          templates: { read: false, write: false },
          broadcasts: { read: false, write: false },
          transactional: { read: false, write: false },
          workspace: { read: false, write: false },
          message_history: { read: false, write: false },
          blog: { read: false, write: false },
          automations: { read: false, write: false }
        })
      } finally {
        setLoadingPermissions(false)
      }
    }

    fetchUserPermissions()
  }, [workspaceId, user])

  // Helper function to check if user has access to a resource
  const hasAccess = (resource: keyof UserPermissions): boolean => {
    if (!userPermissions) return false
    // User needs at least read or write permission to access the resource
    const permissions = userPermissions[resource]
    return permissions?.read || permissions?.write || false
  }

  // Cle selectionnee : la route ET son parametre de recherche (Modeles et Journal sont la meme
  // page ouverte sur deux familles, commerciale ou transactionnelle). Voir veridian_sidebar_model.ts.
  const currentSearch = (matches[matches.length - 1]?.search || {}) as SidebarSearch
  const selectedKey = selectedSidebarKey(currentPath, currentSearch)

  const handleWorkspaceChange = (workspaceId: string) => {
    if (workspaceId === 'new-workspace') {
      // Navigate to workspace creation page or open a modal
      navigate({ to: '/console/workspace/create' })
      return
    }

    navigate({
      to: '/console/workspace/$workspaceId',
      params: { workspaceId }
    })
  }

  // Function to handle workspace settings update
  const handleUpdateWorkspaceSettings = async (settings: FileManagerSettings): Promise<void> => {
    const workspace = workspaces.find((w) => w.id === workspaceId)
    if (!workspace) {
      message.error(t`Workspace not found`)
      return
    }

    try {
      // Update workspace using workspace service
      await workspaceService.update({
        id: workspace.id,
        name: workspace.name,
        settings: {
          ...workspace.settings,
          file_manager: settings
        }
      })

      // Refresh workspaces from context
      await refreshWorkspaces()

      message.success(t`Workspace settings updated successfully`)
    } catch (error: unknown) {
      console.error('Error updating workspace settings:', error)
      const errorMessage = error instanceof Error ? error.message : t`Unknown error`
      message.error(t`Failed to update workspace settings: ${errorMessage}`)
    }
  }

  const flatMenuItems = [
    hasAccess('message_history') && {
      key: 'analytics',
      // icon: <FontAwesomeIcon icon={faChartLine} size="sm" style={{ opacity: 0.7 }} />,
      icon: <LineChartOutlined />,
      label: (
        <Link to="/console/workspace/$workspaceId" params={{ workspaceId }}>
          {t`Dashboard`}
        </Link>
      )
    },
    hasAccess('contacts') && {
      key: 'contacts',
      // icon: <ContactsOutlined />,
      icon: (
        <svg
          xmlns="http://www.w3.org/2000/svg"
          width="16"
          height="16"
          viewBox="0 0 24 24"
          fill="none"
          stroke="currentColor"
          strokeWidth="2"
          strokeLinecap="round"
          strokeLinejoin="round"
          className="lucide lucide-square-user-round-icon lucide-square-user-round opacity-70"
        >
          <path d="M18 21a6 6 0 0 0-12 0" />
          <circle cx="12" cy="11" r="4" />
          <rect width="18" height="18" x="3" y="3" rx="2" />
        </svg>
      ),
      label: (
        <Link to="/console/workspace/$workspaceId/contacts" params={{ workspaceId }}>
          {t`Contacts`}
        </Link>
      )
    },
    hasAccess('lists') && {
      key: 'lists',
      // icon: <FontAwesomeIcon icon={faFolderOpen} size="sm" style={{ opacity: 0.7 }} />,
      icon: <FolderOpenOutlined />,
      label: (
        <Link to="/console/workspace/$workspaceId/lists" params={{ workspaceId }}>
          {t`Lists`}
        </Link>
      )
    },
    hasAccess('templates') && {
      key: 'templates',
      icon: (
        <svg
          xmlns="http://www.w3.org/2000/svg"
          width="16"
          height="16"
          viewBox="0 0 24 24"
          fill="none"
          stroke="currentColor"
          strokeWidth="2"
          strokeLinecap="round"
          strokeLinejoin="round"
          className="lucide lucide-layout-panel-top-icon lucide-layout-panel-top opacity-70"
        >
          <rect width="18" height="7" x="3" y="3" rx="1" />
          <rect width="7" height="7" x="3" y="14" rx="1" />
          <rect width="7" height="7" x="14" y="14" rx="1" />
        </svg>
      ),
      label: (
        <Link
          to="/console/workspace/$workspaceId/templates"
          params={{ workspaceId }}
          search={{ family: 'commercial' }}
        >
          {t`Templates`}
        </Link>
      )
    },
    hasAccess('templates') && {
      key: 'templates-transactional',
      icon: <FontAwesomeIcon icon={faFileLines} size="sm" style={{ opacity: 0.7 }} />,
      label: (
        <Link
          to="/console/workspace/$workspaceId/templates"
          params={{ workspaceId }}
          search={{ family: 'transactional' }}
        >
          {t`Transactional templates`}
        </Link>
      )
    },
    hasAccess('broadcasts') && {
      key: 'broadcasts',
      icon: <FontAwesomeIcon icon={faPaperPlane} size="sm" style={{ opacity: 0.7 }} />,
      label: (
        <Link to="/console/workspace/$workspaceId/broadcasts" params={{ workspaceId }}>
          {t`Broadcasts`}
        </Link>
      )
    },
    hasAccess('automations') && {
      key: 'automations',
      icon: (
        <svg
          xmlns="http://www.w3.org/2000/svg"
          width="16"
          height="16"
          viewBox="0 0 24 24"
          fill="none"
          stroke="currentColor"
          strokeWidth="2"
          strokeLinecap="round"
          strokeLinejoin="round"
          className="lucide lucide-workflow-icon lucide-workflow opacity-70"
        >
          <rect width="8" height="8" x="3" y="3" rx="2" />
          <path d="M7 11v4a2 2 0 0 0 2 2h4" />
          <rect width="8" height="8" x="13" y="13" rx="2" />
        </svg>
      ),
      label: (
        <Link to="/console/workspace/$workspaceId/automations" params={{ workspaceId }}>
          {t`Automations`}
        </Link>
      )
    },
    hasAccess('transactional') && {
      key: 'transactional-notifications',
      icon: <FontAwesomeIcon icon={faTerminal} size="sm" style={{ opacity: 0.7 }} />,
      label: (
        <Link
          to="/console/workspace/$workspaceId/transactional-notifications"
          params={{ workspaceId }}
        >
          {t`Sending API / SMTP Bridge`}
        </Link>
      )
    },
    hasAccess('message_history') && veridianInboxMenuItem(workspaceId),
    hasAccess('message_history') && {
      key: 'sending-profiles',
      icon: <MailOutlined />,
      label: (
        <Link to="/console/workspace/$workspaceId/sending-profiles" params={{ workspaceId }}>
          {t`Sending profiles`}
        </Link>
      )
    },
    hasAccess('message_history') && {
      key: 'logs',
      icon: <FontAwesomeIcon icon={faBarsStaggered} size="sm" style={{ opacity: 0.7 }} />,
      label: (
        <Link
          to="/console/workspace/$workspaceId/logs"
          params={{ workspaceId }}
          search={{ type: 'commercial' }}
        >
          {t`Sending log`}
        </Link>
      )
    },
    hasAccess('automations') && {
      key: 'send-queue',
      icon: <InboxOutlined />,
      label: (
        <Link to="/console/workspace/$workspaceId/send-queue" params={{ workspaceId }}>
          {t`Send queue`}
        </Link>
      )
    },
    hasAccess('automations') &&
      hasAccess('contacts') &&
      hasAccess('message_history') && {
        key: 'reconcile',
        icon: <AuditOutlined />,
        label: (
          <Link to="/console/workspace/$workspaceId/reconcile" params={{ workspaceId }}>
            {t`Discrepancies`}
          </Link>
        )
      },
    hasAccess('message_history') && {
      key: 'logs-transactional',
      icon: <FontAwesomeIcon icon={faBarsStaggered} size="sm" style={{ opacity: 0.7 }} />,
      label: (
        <Link
          to="/console/workspace/$workspaceId/logs"
          params={{ workspaceId }}
          search={{ type: 'transactional' }}
        >
          {t`Transactional log`}
        </Link>
      )
    },
    hasAccess('workspace') && {
      key: 'settings',
      icon: <SettingOutlined />,
      label: (
        <Link to="/console/workspace/$workspaceId/settings" params={{ workspaceId }}>
          {t`Settings`}
        </Link>
      )
    }
  ].filter((item) => Boolean(item)) as Array<{ key: string; icon: React.ReactNode; label: React.ReactNode }>

  // Sidebar en deux groupes (lot 4, 07/10/2026) : Prospection (tout le commercial, profils
  // d envoi compris) et Transactionnel (modeles, API d envoi + SMTP Bridge, journal).
  const menuByKey = Object.fromEntries(flatMenuItems.map((item) => [item.key, item]))
  const pick = (keys: readonly string[]) => keys.map((key) => menuByKey[key]).filter(Boolean)
  const makeGroup = (key: string, label: string, keys: readonly string[]) => {
    const children = pick(keys)
    return children.length > 0 ? [{ type: 'group' as const, key: `group-${key}`, label, children }] : []
  }
  const menuItems = [
    ...pick(['analytics']),
    ...makeGroup('prospection', t`Prospection`, SIDEBAR_GROUP_KEYS.prospection),
    ...makeGroup('transactional', t`Transactional`, SIDEBAR_GROUP_KEYS.transactional),
    ...pick(['settings'])
  ]

  // Wordmark + Menu items (réutilisé par le Sider desktop et le Drawer mobile)
  const sidebarMenu = (
    <ConfigProvider theme={{ components: { Menu: { itemHeight: !isMobile && shortScreen ? 32 : 40 } } }}>
      <Menu
        mode="inline"
        selectedKeys={[selectedKey]}
        style={{
          // Desktop : le menu occupe l espace restant de la colonne flex et SCROLLE seul
          // (plus de hauteur calculee en dur : le pied de sidebar n est plus superpose).
          height: isMobile ? 'auto' : undefined,
          flex: isMobile ? undefined : '1 1 auto',
          minHeight: 0,
          overflowY: isMobile ? undefined : 'auto',
          overflowX: 'hidden',
          borderRight: 0,
          backgroundColor: '#F9F9F9',
          fontSize: '13px',
          fontWeight: 600
        }}
        items={loadingPermissions ? [] : menuItems}
        theme="light"
        onClick={() => {
          // En mobile, refermer le Drawer quand l'utilisateur navigue
          if (isMobile) setDrawerOpen(false)
        }}
      />
    </ConfigProvider>
  )

  // Marge gauche du Content : 0 en mobile (Drawer overlay), sinon largeur Sider
  const contentMarginLeft = isMobile ? 0 : collapsed ? '80px' : '250px'
  const headerWidth = isMobile
    ? '100%'
    : `calc(100% - ${collapsed ? '80px' : '250px'})`
  const headerLeft = isMobile ? 0 : undefined

  if (spaceAccess !== 'ok') return <VeridianSpaceDenied access={spaceAccess} email={user?.email} />

  return (
    <VeridianBrandProvider workspaceId={workspaceId}>
    <ContactsCsvUploadProvider>
      <Layout style={{ minHeight: '100vh', backgroundColor: '#F9F9F9' }}>
        <Layout>
          {/* === Sider desktop : caché en mobile, remplacé par le Drawer === */}
          {!isMobile && (
            <Sider
              width={250}
              theme="light"
              style={{
                position: 'fixed',
                height: '100vh',
                left: 0,
                top: 0,
                overflow: 'hidden',
                zIndex: 10,
                backgroundColor: '#F9F9F9'
              }}
              collapsible
              collapsed={collapsed}
              trigger={null}
              className="border-r border-gray-200"
            >
              {/* Colonne flex pleine hauteur : logo (fixe) / menu (scroll) / pied (fixe, dans le flux).
                  Aucun position fixed : le pied ne peut recouvrir aucune entree, a aucune hauteur. */}
              <div
                data-testid="sidebar-column"
                style={{ display: 'flex', flexDirection: 'column', height: '100vh', minHeight: 0 }}
              >
                <div
                  style={{
                    height: '64px',
                    flex: '0 0 64px',
                    display: 'flex',
                    alignItems: 'center',
                    justifyContent: collapsed ? 'center' : 'flex-start',
                    paddingLeft: collapsed ? 0 : 24,
                    borderBottom: '1px solid #f0f0f0'
                  }}
                >
                  {/* === Veridian patch — wordmark veridian.mail (ticket DA 2026-05-22) */}
                  <VeridianLogo collapsed={collapsed} size={19} />
                </div>
                {sidebarMenu}
                <div
                  data-testid="sidebar-footer"
                  style={{
                    flex: '0 0 auto',
                    padding: '8px 16px 16px',
                    borderTop: '1px solid #f0f0f0',
                    backgroundColor: '#F9F9F9'
                  }}
                >
                  <div
                    style={{
                      textAlign: 'center',
                      fontSize: '9px',
                      color: '#000',
                      opacity: 0.7,
                      marginBottom: '8px'
                    }}
                  >
                    v{window.VERSION || '1.0'}
                  </div>
                  <Button
                    type="text"
                    block
                    icon={<FontAwesomeIcon icon={collapsed ? faAngleRight : faAngleLeft} />}
                    onClick={() => setCollapsed(!collapsed)}
                  >
                    {!collapsed && t`Collapse`}
                  </Button>
                </div>
              </div>
            </Sider>
          )}

          {/* === Drawer mobile : sidebar coulissante depuis la gauche === */}
          {isMobile && (
            <Drawer
              placement="left"
              open={drawerOpen}
              onClose={() => setDrawerOpen(false)}
              width={280}
              styles={{
                body: { padding: 0, backgroundColor: '#F9F9F9' },
                header: { display: 'none' }
              }}
              aria-label={t`Navigation menu`}
            >
              <div
                style={{
                  height: '64px',
                  display: 'flex',
                  alignItems: 'center',
                  paddingLeft: 24,
                  borderBottom: '1px solid #f0f0f0'
                }}
              >
                <VeridianLogo collapsed={false} size={19} />
              </div>
              {sidebarMenu}
              <div
                style={{
                  borderTop: '1px solid #f0f0f0',
                  textAlign: 'center',
                  fontSize: '9px',
                  color: '#000',
                  opacity: 0.7,
                  padding: '8px'
                }}
              >
                v{window.VERSION || '1.0'}
              </div>
            </Drawer>
          )}

          <Header
            style={{
              position: 'fixed',
              top: 0,
              right: 0,
              left: headerLeft,
              width: headerWidth,
              height: '64px',
              backgroundColor: '#F9F9F9',
              borderBottom: '1px solid #f0f0f0',
              padding: isMobile ? '0 12px' : '0 24px',
              display: 'flex',
              alignItems: 'center',
              justifyContent: 'space-between',
              zIndex: 9,
              transition: 'width 0.2s'
            }}
          >
            <Space size="small">
              {/* Bouton hamburger : visible uniquement en mobile, ouvre le Drawer */}
              {isMobile && (
                <Button
                  type="text"
                  icon={<MenuOutlined />}
                  onClick={() => setDrawerOpen(true)}
                  aria-label={t`Open navigation menu`}
                  data-testid="mobile-menu-toggle"
                />
              )}
              {/* === Veridian patch === Lien discret retour Hub si managed */}
              {!isMobile && <VeridianBrandHeaderLink />}
              <Select
                value={workspaceId}
                variant="filled"
                onChange={handleWorkspaceChange}
                style={{ width: isCompactTopbar ? 140 : 200 }}
                placeholder={t`Select workspace`}
                options={[
                  ...workspaces.map((workspace: Workspace) => ({
                    label: (
                      <Space size="small">
                        {workspace.settings.logo_url && (
                          <img
                            src={workspace.settings.logo_url}
                            alt=""
                            style={{
                              height: '14px',
                              width: '14px',
                              objectFit: 'contain',
                              verticalAlign: 'middle',
                              display: 'inline-block'
                            }}
                          />
                        )}
                        {workspace.name}
                      </Space>
                    ),
                    value: workspace.id
                  })),
                  ...(isRootUser(user?.email)
                    ? [
                        {
                          label: (
                            <Space className="text-indigo-500">
                              <FontAwesomeIcon icon={faPlus} /> {t`New workspace`}
                            </Space>
                          ),
                          value: 'new-workspace'
                        }
                      ]
                    : [])
                ]}
              />
            </Space>
            <Space size={isCompactTopbar ? 'small' : 'middle'}>
              <VeridianMonIA workspaceId={workspaceId} />
              {/* En desktop / tablette : actions Help + Language visibles à part.
                  Sous 576px : compactées dans le menu Avatar pour libérer l'espace. */}
              {!isCompactTopbar && (
                <>
                  <Dropdown
                    trigger={['click']}
                    menu={{
                      items: [
                        {
                          key: 'docs',
                          label: (
                            <a
                              href="https://veridian.site"
                              target="_blank"
                              rel="noopener noreferrer"
                            >
                              <FontAwesomeIcon icon={faFileLines} className="mr-2" />{' '}
                              {t`Documentation`}
                            </a>
                          )
                        }
                      ]
                    }}
                    placement="bottomRight"
                  >
                    <Button
                      color="default"
                      variant="filled"
                      icon={<FontAwesomeIcon icon={faQuestionCircle} />}
                    >
                      {t`Help`}
                    </Button>
                  </Dropdown>
                  <LanguageSwitcher />
                </>
              )}
              <Dropdown
                menu={{
                  items: [
                    // En topbar compact, Help + Language sont rangés dans le menu Avatar
                    ...(isCompactTopbar
                      ? [
                          {
                            key: 'help',
                            label: (
                              <a
                                href="https://veridian.site"
                                target="_blank"
                                rel="noopener noreferrer"
                              >
                                <Space>
                                  <FontAwesomeIcon icon={faQuestionCircle} />
                                  {t`Help`}
                                </Space>
                              </a>
                            )
                          },
                          {
                            key: 'language',
                            label: (
                              <Space>
                                <GlobalOutlined />
                                <LanguageSwitcher />
                              </Space>
                            )
                          },
                          { type: 'divider' as const }
                        ]
                      : []),
                    {
                      key: 'logout',
                      label: (
                        <Space>
                          <FontAwesomeIcon
                            icon={faPowerOff}
                            size="sm"
                            style={{ opacity: 0.7 }}
                          />
                          {t`Logout`}
                        </Space>
                      ),
                      // Par la page de déconnexion : elle seule pose le repère et ferme aussi le compte Veridian (fiche 109).
                      onClick: () => void navigate({ to: '/console/logout' })
                    }
                  ]
                }}
                trigger={['click']}
                placement="bottomRight"
              >
                <Button
                  type="text"
                  data-testid="user-menu-toggle"
                  title={userName ? `${userName} <${user?.email}>` : user?.email}
                >
                  <Space size="small">
                    <Avatar src={getGravatarUrl(user?.email)} size={24} />
                    {/* Email visible seulement des xl (1200px) : en dessous (tablette, fenetre
                        reduite, zoom) il debordait de l en-tete ; l adresse reste en infobulle.
                        Plafonne et tronque au-dela pour ne jamais pousser l en-tete. */}
                    {screens.xl && (
                      <span
                        style={{
                          display: 'inline-block',
                          maxWidth: 220,
                          overflow: 'hidden',
                          textOverflow: 'ellipsis',
                          whiteSpace: 'nowrap',
                          verticalAlign: 'middle'
                        }}
                      >
                        {/* Le nom du Hub d'abord (users.name) ; l'adresse quand le compte n'a pas de nom (25/12/2026). */}
                        {userName || user?.email}
                      </span>
                    )}
                    <DownOutlined style={{ fontSize: '10px' }} />
                  </Space>
                </Button>
              </Dropdown>
            </Space>
          </Header>
          <Layout
            style={{
              marginLeft: contentMarginLeft,
              marginTop: '64px',
              padding: isSettingsPage ? '0' : isMobile ? '12px' : '24px',
              transition: 'margin-left 0.2s',
              backgroundColor: '#F9F9F9'
            }}
          >
            <Content style={{ backgroundColor: '#F9F9F9' }}>
              {/* === Veridian patch === bandeau soft-delete persistant.
                  Affiché uniquement si middleware backend signale via
                  header X-Tenant-Soft-Deleted. */}
              <VeridianSoftDeleteBanner workspaceId={workspaceId} />
              {/* === Veridian patch === « Reliez la boîte qui enverra vos mails » : accueil au premier arrivé,
                  bannière tant qu'aucune boîte d'envoi n'est reliée (veridian_sending_setup.tsx). */}
              <VeridianSendingSetup
                key={workspaceId}
                workspaceId={workspaceId}
                integrations={workspaces.find((w) => w.id === workspaceId)?.integrations}
                onChanged={refreshWorkspaces}
                ownerEmail={user?.email ?? ''}
              />
              <FileManagerProvider
                key={`fm-${workspaceId}-${!userPermissions?.templates?.write}`}
                settings={workspaces.find((w) => w.id === workspaceId)?.settings.file_manager}
                onUpdateSettings={handleUpdateWorkspaceSettings}
                readOnly={!userPermissions?.templates?.write}
              >
                <Outlet />
              </FileManagerProvider>
              {/* === Veridian patch === footer co-brand affiché uniquement
                  en mode veridian-managed. */}
              <VeridianBrandFooter />
            </Content>
          </Layout>
        </Layout>
      </Layout>
    </ContactsCsvUploadProvider>
    </VeridianBrandProvider>
  )
}
