import { beforeEach, describe, expect, it } from 'vitest'
import { setLocale, setLocalePref, uiErrText, uiText, useI18n } from '@/composables/useI18n'

// 只测「前端自己可控」的部分：界面文案、参数替换、后端 code 的回退。
// 后端 uimsg_test.go 负责保证 code 在 zh/en 两份字典里都存在。
describe('i18n', () => {
  beforeEach(() => {
    localStorage.clear()
    setLocale('zh')
  })

  it('translates UI keys and switches locale', () => {
    const { t } = useI18n()
    expect(t('nav_overview')).toBe('概览')
    setLocale('en')
    expect(t('nav_overview')).toBe('Overview')
  })

  it('localizes mirror slugs inside backend-provided params', () => {
    const ref = {
      code: 'msg_install_from_mirror',
      params: { mirror: 'aliyun', pkg: 'dsh', version: '0.2.2' }
    }
    expect(uiText('', ref)).toBe('正在从 阿里云 下载 dsh@0.2.2')
    setLocale('en')
    expect(uiText('', ref)).toBe('Downloading dsh@0.2.2 from Aliyun')
  })

  it('falls back to the backend original text when code is unknown', () => {
    expect(uiText('后端原文', { code: 'err_not_in_frontend' })).toBe('后端原文')
    expect(uiText('', undefined, 'fallback')).toBe('fallback')
  })

  // 自动档：按浏览器首选语言判定（中文 → 中文，其余一律英文）。
  // 只看首选语言：languages 列表里排第二的 zh 不代表用户优先要中文。
  function stubBrowserLanguage(language: string, languages: string[]) {
    Object.defineProperty(window.navigator, 'language', { value: language, configurable: true })
    Object.defineProperty(window.navigator, 'languages', { value: languages, configurable: true })
  }

  it('resolves the auto mode from the browser language', () => {
    const { locale, localePref, t } = useI18n()
    stubBrowserLanguage('zh-CN', ['zh-CN', 'en'])
    setLocalePref('auto')
    expect(localePref.value).toBe('auto')
    expect(locale.value).toBe('zh')
    expect(t('nav_overview')).toBe('概览')

    stubBrowserLanguage('en-US', ['en-US', 'zh-CN'])
    setLocalePref('auto')
    expect(locale.value).toBe('en')
    expect(t('nav_overview')).toBe('Overview')

    // 非中文一律英文：不认识的语种也走英文
    stubBrowserLanguage('ja-JP', ['ja-JP'])
    setLocalePref('auto')
    expect(locale.value).toBe('en')

    // 偏好落盘的是 'auto'，不是判定结果（否则下次启动就变成显式选择了）
    expect(localStorage.getItem('console-language')).toBe('auto')
  })

  it('keeps an explicit choice even when the browser language differs', () => {
    const { locale, localePref } = useI18n()
    stubBrowserLanguage('zh-CN', ['zh-CN'])
    setLocalePref('en')
    expect(localePref.value).toBe('en')
    expect(locale.value).toBe('en')
    expect(localStorage.getItem('console-language')).toBe('en')
  })

  it('renders ApiError-like objects through uiErrText', () => {
    expect(uiErrText({ code: 'err_need_version', params: {} }, 'fallback')).toBe('缺少 version')
    expect(uiErrText(new Error('boom'), 'fallback')).toBe('boom')
  })
})
