// fnosApp.ts —— 判断当前页面是否运行在「飞牛 App」的内置 WebView 里。
//
// 飞牛 App 的 WebView 在 UA 里带 `FNAppType/<类型>`；桌面浏览器与普通手机浏览器
// 都没有。用途：App 内某些依赖宿主桥接的能力（如目录授权、入口用 iframe 打开）
// 与浏览器行为不同。

export function isFnosApp(userAgent = navigator.userAgent || ''): boolean {
  return /FNAppType\//.test(userAgent)
}
