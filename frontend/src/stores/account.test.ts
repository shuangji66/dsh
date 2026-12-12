import { beforeEach, describe, expect, it, vi } from 'vitest'
import { createPinia, setActivePinia } from 'pinia'
import { nextTick } from 'vue'
import type { DshStatus } from '@/serverapi'

// 只替换账号相关的两个接口：测试关心的是「什么时候再拉一次」，不是请求本身。
const { accountCalls } = vi.hoisted(() => ({ accountCalls: vi.fn() }))
vi.mock('@/serverapi', () => ({
  api: {
    account: () => accountCalls(),
    accountLoginStatus: async () => ({ phase: 'idle' })
  }
}))

// vi.mock 会被 vitest 提升到文件顶部，这两条 import 放在它之后读起来更清楚（运行时等价）。
import { useAccountStore } from '@/stores/account'
import { useSettingsStore } from '@/stores/settings'

// 切换 dsh 版本 / 更新插件市场都会重启 dsh：重启窗口里 /api/account 必然失败，以前要用户
// 手动点一次「重试」。现在盯 /api/dsh/status 的 ready（凭据可用）自动补拉，见
// stores/account.ts 的 recoverAfterDshReady。这两条用例守住「补拉」与「不重复拉」。
describe('account store：dsh 就绪后自动补拉账号快照', () => {
  beforeEach(() => {
    setActivePinia(createPinia())
    accountCalls.mockReset()
  })

  function dshStatus(patch: Partial<DshStatus>): DshStatus {
    return { running: true, pid: 1, startedAt: '', dshPort: 0, proxyPort: 0, locked: true, ...patch }
  }

  it('dsh 由「启动中」变就绪后补拉一次，卡片从「正在启动」恢复', async () => {
    const account = useAccountStore()
    const settings = useSettingsStore()

    accountCalls.mockResolvedValue({ available: false, signedIn: false })
    await account.refresh()
    expect(account.unavailable).toBe(true)

    // 重启中：进程在，但本代凭据还没落定 → 卡片显示「正在启动」
    settings.status = dshStatus({ ready: false })
    await nextTick()
    expect(account.dshStarting).toBe(true)

    accountCalls.mockResolvedValue({ available: true, signedIn: true, name: 'qian' })
    settings.status = dshStatus({ ready: true })
    await nextTick()

    await vi.waitFor(() => expect(accountCalls).toHaveBeenCalledTimes(2))
    expect(account.unavailable).toBe(false)
    expect(account.dshStarting).toBe(false)
  })

  it('页面打开时 dsh 本来就绪：不重复拉（init 已经拉过）', async () => {
    const account = useAccountStore()
    const settings = useSettingsStore()

    accountCalls.mockResolvedValue({ available: true, signedIn: true })
    await account.refresh()

    settings.status = dshStatus({ ready: true })
    await nextTick()
    await nextTick()

    expect(accountCalls).toHaveBeenCalledTimes(1)
  })
})
