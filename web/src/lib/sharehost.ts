// 分享地址（R-622）：Hub 发现请求来自设置里的分享地址时，在网页入口的 <head> 里加 <meta name="ks-share-host">。
// 网页据此只显示访客页：打开根路径或所有者页面时不显示登录页和所有者界面；不注册 Service Worker；访客上传按 Cloudflare 免费版的上限先挡。
// 后端不按域名限路由，所有者接口本来就要求登录。

export const SHARE_HOST_UPLOAD_MB = 100

export const onShareHost = (doc: Pick<Document, 'querySelector'> = document) => !!doc.querySelector('meta[name="ks-share-host"]')

// shareHostTooBig：分享地址上超过上限的文件返回提示文字，否则返回空。
export function shareHostTooBig(size: number, msg: (mb: number) => string, share = onShareHost()): string {
  return share && size > SHARE_HOST_UPLOAD_MB * 1024 * 1024 ? msg(SHARE_HOST_UPLOAD_MB) : ''
}
