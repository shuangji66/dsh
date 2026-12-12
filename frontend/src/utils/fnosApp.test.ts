import { describe, expect, it } from 'vitest'
import { isFnosApp } from '@/utils/fnosApp'

describe('fnosApp', () => {
  it('detects the app WebView', () => {
    expect(isFnosApp('Mozilla/5.0 (iPhone) FNAppType/iOS FNAppVer/1.38.0')).toBe(true)
    expect(isFnosApp('Mozilla/5.0 (Linux; Android 15) FNAppType/Android')).toBe(true)
    expect(isFnosApp('Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7)')).toBe(false)
    expect(isFnosApp('')).toBe(false)
  })
})
