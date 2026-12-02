import { beforeEach, describe, expect, it, vi } from 'vitest'

vi.mock('./veridian_profile_ops', () => ({ setUsage: vi.fn() }))

import { setUsage } from './veridian_profile_ops'
import { setUsageWithConfirmation } from './veridian_usage_confirm'

const needTransactional = Object.assign(new Error('Le rôle transactionnel est tenu par Brevo'), {
  code: 'confirm_transactional'
})

describe('setUsageWithConfirmation', () => {
  beforeEach(() => {
    vi.mocked(setUsage).mockReset()
  })

  it('demande la confirmation puis rejoue avec replaceTransactional', async () => {
    vi.mocked(setUsage).mockRejectedValueOnce(needTransactional).mockResolvedValueOnce(undefined)
    const ask = vi.fn().mockResolvedValue(true)
    await expect(setUsageWithConfirmation('ws-1', 'log', 'transactional', ask)).resolves.toBe(true)
    expect(ask).toHaveBeenCalledWith('Le rôle transactionnel est tenu par Brevo')
    expect(setUsage).toHaveBeenLastCalledWith('ws-1', 'log', 'transactional', { replaceTransactional: true })
  })

  it('annulée : rien n est rejoué, le changement ne part pas', async () => {
    vi.mocked(setUsage).mockRejectedValueOnce(needTransactional)
    const ask = vi.fn().mockResolvedValue(false)
    await expect(setUsageWithConfirmation('ws-1', 'log', 'transactional', ask)).resolves.toBe(false)
    expect(setUsage).toHaveBeenCalledTimes(1)
  })

  it('une erreur qui n est pas une demande de confirmation remonte telle quelle', async () => {
    vi.mocked(setUsage).mockRejectedValueOnce(Object.assign(new Error('Profil non vérifié'), { code: 'unverified' }))
    const ask = vi.fn()
    await expect(setUsageWithConfirmation('ws-1', 'log', 'transactional', ask)).rejects.toThrow('Profil non vérifié')
    expect(ask).not.toHaveBeenCalled()
  })

  it('pause puis remplacement : deux confirmations, chacune explicite', async () => {
    vi.mocked(setUsage)
      .mockRejectedValueOnce(needTransactional)
      .mockRejectedValueOnce(Object.assign(new Error('Ce profil est en pause'), { code: 'confirm_resume' }))
      .mockResolvedValueOnce(undefined)
    const ask = vi.fn().mockResolvedValue(true)
    await expect(setUsageWithConfirmation('ws-1', 'log', 'transactional', ask)).resolves.toBe(true)
    expect(setUsage).toHaveBeenLastCalledWith('ws-1', 'log', 'transactional', { replaceTransactional: true, resume: true })
  })
})
