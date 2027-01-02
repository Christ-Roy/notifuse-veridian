// Corbeille des contacts ou des campagnes (fiche 137). Restaurer ne fait partir aucun mail. Effacer pour de bon demande une confirmation.
import React, { useState } from 'react'
import { Alert, App, Button, Drawer, Empty, Input, Popconfirm, Space, Table, Tooltip, Typography } from 'antd'
import { DeleteOutlined } from '@ant-design/icons'
import { useQuery, useQueryClient } from '@tanstack/react-query'
import { useLingui } from '@lingui/react/macro'

import { corbeilleService, type CorbeilleEntree, type CorbeilleGenre } from '../../services/api/veridian_corbeille'

const { Text } = Typography

interface Props {
  workspaceId: string
  genre: CorbeilleGenre
  /** Droit d'écrire sur ce genre d'objet : sans lui, la corbeille se lit seulement. */
  droitEcrire: boolean
  /** Clé React Query de la liste à rafraîchir après une restauration. */
  rafraichir: readonly unknown[]
}

const jour = (iso: string) => new Intl.DateTimeFormat(undefined, { day: '2-digit', month: '2-digit', year: 'numeric' }).format(new Date(iso))

export const VeridianCorbeille: React.FC<Props> = ({ workspaceId, genre, droitEcrire, rafraichir }) => {
  const { t } = useLingui()
  const { message } = App.useApp()
  const queryClient = useQueryClient()
  const [ouverte, setOuverte] = useState(false)
  const [recherche, setRecherche] = useState('')
  const [choisies, setChoisies] = useState<string[]>([])
  const [occupe, setOccupe] = useState(false)
  const cle = ['veridian-corbeille', workspaceId, genre]
  const q = useQuery({
    queryKey: [...cle, recherche],
    queryFn: () => corbeilleService.liste(workspaceId, genre, recherche),
    enabled: ouverte,
    retry: false
  })

  const jouer = async (ids: string[], geste: (id: string) => Promise<unknown>, fini: (n: number) => string) => {
    setOccupe(true)
    let faits = 0
    try {
      for (const id of ids) {
        await geste(id)
        faits++
      }
      message.success(fini(faits))
    } catch {
      const manquants = ids.length - faits
      message.error(t`${faits} done, ${manquants} not done. Try again.`)
    } finally {
      setOccupe(false)
      setChoisies([])
      void queryClient.invalidateQueries({ queryKey: cle })
      void queryClient.invalidateQueries({ queryKey: rafraichir })
    }
  }
  const restaurer = (ids: string[]) => jouer(ids, (id) => corbeilleService.restaurer(workspaceId, id), (n) => t`${n} restored. No mail was sent.`)
  const effacer = (id: string) => jouer([id], (x) => corbeilleService.vider(workspaceId, x), () => t`Erased for good.`)

  return (
    <>
      <Button icon={<DeleteOutlined />} onClick={() => setOuverte(true)}>
        {t`Trash`}
      </Button>
      <Drawer
        title={genre === 'contact' ? t`Deleted contacts` : t`Deleted campaigns`}
        open={ouverte}
        onClose={() => setOuverte(false)}
        width={Math.min(760, window.innerWidth)}
        destroyOnHidden
      >
        <Space direction="vertical" size="middle" style={{ width: '100%' }}>
          <Text type="secondary">
            {genre === 'contact'
              ? t`Recoverable for at least 30 days, with lists, history and opt-outs. Restoring sends no mail and starts no sequence.`
              : t`Recoverable for at least 30 days. A scheduled campaign comes back as a draft: nothing is sent.`}
          </Text>
          <Space wrap>
            <Input.Search allowClear placeholder={t`Search`} aria-label={t`Search`} onSearch={(v) => setRecherche(v.trim())} style={{ width: 260 }} />
            {droitEcrire && (
              <Button type="primary" disabled={choisies.length === 0} loading={occupe} onClick={() => void restaurer(choisies)}>
                {t`Restore the selection`}
              </Button>
            )}
          </Space>
          {q.isError ? (
            <Alert
              type="warning"
              showIcon
              message={t`The trash cannot be read right now.`}
              action={
                <Button size="small" onClick={() => void q.refetch()}>
                  {t`Retry`}
                </Button>
              }
            />
          ) : (
            <Table<CorbeilleEntree>
              size="small"
              rowKey="id"
              loading={q.isLoading}
              dataSource={q.data ?? []}
              pagination={{ pageSize: 20, hideOnSinglePage: true }}
              scroll={{ x: true }}
              locale={{ emptyText: <Empty image={Empty.PRESENTED_IMAGE_SIMPLE} description={t`Nothing in the trash.`} /> }}
              rowSelection={droitEcrire ? { selectedRowKeys: choisies, onChange: (k) => setChoisies(k as string[]) } : undefined}
              columns={[
                {
                  title: genre === 'contact' ? t`Contact` : t`Campaign`,
                  key: 'quoi',
                  render: (_, e) => (
                    <>
                      <div>{genre === 'contact' ? e.cle : e.titre || e.cle}</div>
                      {genre === 'contact' && e.titre && <Text type="secondary">{e.titre}</Text>}
                    </>
                  )
                },
                {
                  title: t`Deleted on`,
                  key: 'quand',
                  render: (_, e) => <Tooltip title={e.supprime_par}>{jour(e.supprime_le)}</Tooltip>
                },
                { title: t`Kept at least until`, key: 'garde', render: (_, e) => jour(e.garde_au_moins) },
                {
                  key: 'gestes',
                  align: 'right',
                  render: (_, e) =>
                    droitEcrire && (
                      <Space>
                        <Button size="small" disabled={occupe} onClick={() => void restaurer([e.id])}>
                          {t`Restore`}
                        </Button>
                        <Popconfirm
                          title={t`Erase for good? It can no longer be restored.`}
                          okText={t`Erase for good`}
                          cancelText={t`Cancel`}
                          okButtonProps={{ danger: true }}
                          onConfirm={() => void effacer(e.id)}
                        >
                          <Button size="small" type="text" danger disabled={occupe}>
                            {t`Erase`}
                          </Button>
                        </Popconfirm>
                      </Space>
                    )
                }
              ]}
            />
          )}
        </Space>
      </Drawer>
    </>
  )
}
