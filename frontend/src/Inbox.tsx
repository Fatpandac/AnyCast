import { FormEvent, useEffect, useRef, useState } from "react"
import { request } from "@/api"
import { usePublicOrigin } from "@/publicOrigin"
import { Alert, AlertDescription } from "@/components/ui/alert"
import { Badge } from "@/components/ui/badge"
import { Button } from "@/components/ui/button"
import { Card, CardContent, CardDescription, CardHeader, CardTitle } from "@/components/ui/card"
import { Input } from "@/components/ui/input"
import { Label } from "@/components/ui/label"

const statusLabels = { queued: "排队中", downloading: "下载中", ready: "已发布", failed: "下载失败" }
const failureText: Record<string, string> = {
  youtube_cookie_expired: "YouTube 拒绝下载（HTTP 403），日志提示 Cookie 已失效。请检查后再重试。",
  youtube_forbidden: "YouTube 拒绝下载（HTTP 403）。请检查视频的访问权限及 Cookie 设置。",
  download_failed: "下载或转码未完成。可以在运行日志中查看具体原因。",
}
type Item = { id: string; source_url: string; title: string; status: keyof typeof statusLabels; attempt?: number; failure_code?: string }

export function Inbox({ goBack }: {goBack: () => void}) {
  const [url, setUrl] = useState(() => new URLSearchParams(location.search).get("url") ?? "")
  const [items, setItems] = useState<Item[]>([])
  const [revision, refresh] = useState(0)
  const [busy, setBusy] = useState(false)
  const submitting = useRef(false)
  const activePoll = useRef<AbortController | null>(null)
  const [message, setMessage] = useState("")
  const [error, setError] = useState("")
  const [listError, setListError] = useState("")
  const { origin: publicOrigin, failed: publicOriginFailed } = usePublicOrigin()
  const [pairing, setPairing] = useState(() => sessionStorage.getItem("anycast:pair-inbox-status") ?? "")
  const prefix = location.pathname.endsWith("/admin/inbox") ? location.pathname.slice(0, -"/admin/inbox".length) : ""
  const onBoundOrigin = !publicOrigin || publicOrigin === location.origin
  const feed = prefix + "/inbox/feed.xml"

  useEffect(() => {
    const update = () => setPairing(sessionStorage.getItem("anycast:pair-inbox-status") ?? "")
    const refreshAfterInstall = () => {
      const key = "anycast:pair-inbox"
      const pending = sessionStorage.getItem(key)
      if (document.visibilityState !== "visible" || !pending || Date.now() - Number(pending) > 10 * 60 * 1000 ||
          sessionStorage.getItem(key + ":reloaded") === pending) return
      sessionStorage.setItem(key + ":reloaded", pending)
      location.reload()
    }
    window.addEventListener("anycast:inbox-pairing", update)
    window.addEventListener("focus", refreshAfterInstall)
    document.addEventListener("visibilitychange", refreshAfterInstall)
    return () => {
      window.removeEventListener("anycast:inbox-pairing", update)
      window.removeEventListener("focus", refreshAfterInstall)
      document.removeEventListener("visibilitychange", refreshAfterInstall)
    }
  }, [])

  function beginInstall() {
    sessionStorage.setItem("anycast:pair-inbox", String(Date.now()))
    sessionStorage.setItem("anycast:pair-inbox-status", "pending")
    setPairing("pending")
  }

  useEffect(() => {
    const abort = new AbortController()
    activePoll.current = abort
    let timer: ReturnType<typeof setTimeout>
    async function load() {
      try {
        const data = await request<{items: Item[]}>("/api/admin/inbox", {signal: abort.signal, cache: "no-store"})
        if (!abort.signal.aborted) { setItems(data.items); setListError("") }
      } catch (e) {
        if (!abort.signal.aborted) setListError(e instanceof Error ? e.message : "无法读取队列")
      } finally {
        if (!abort.signal.aborted) timer = setTimeout(() => void load(), 5000)
      }
    }
    void load()
    return () => { abort.abort(); clearTimeout(timer) }
  }, [revision])

  async function submit(path: string, video?: string) {
    if (submitting.current) return
    submitting.current = true
    setBusy(true); setMessage(""); setError("")
    try {
      const result = await request<Item>(path, {method: "POST"})
      // The mutation result is newer than any poll that started before it.
      activePoll.current?.abort()
      setItems(current => current.some(item => item.id === result.id)
        ? current.map(item => item.id === result.id ? result : item)
        : [result, ...current].slice(0, 100))
      setListError("")
      setMessage(result.status === "ready" ? "这一集已在 RSS 中。" :
        result.status === "downloading" ? "这一集正在下载，无需重复添加。" :
        result.status === "failed" ? "任务状态已更新，请查看当前失败原因后再重试。" :
        "已加入下载队列，完成后会自动出现在 RSS 中。")
      if (video !== undefined) setUrl(current => current.trim() === video ? "" : current)
      refresh(n => n + 1)
    } catch (e) { setError(e instanceof Error ? e.message : "提交失败") }
    finally { submitting.current = false; setBusy(false) }
  }

  function retry(item: Item) {
    if (item.status !== "failed" || item.attempt === undefined) return
    void submit("/api/admin/inbox/" + encodeURIComponent(item.id) + "/retry?attempt=" + item.attempt)
  }

  return <main className="mx-auto grid max-w-3xl gap-5 px-4 py-6">
    <div className="flex items-center justify-between gap-3">
      <h1 className="text-xl font-semibold">视频收件箱</h1>
      <Button variant="outline" onClick={goBack}>返回后台</Button>
    </div>
    <Card>
      <CardHeader><CardTitle>稍后听</CardTitle><CardDescription>粘贴单个视频链接，音频下载完成后会加入同一个播客。</CardDescription></CardHeader>
      <CardContent className="grid gap-4">
        <form onSubmit={(e: FormEvent) => {
          e.preventDefault()
          const video = url.trim()
          if (video) void submit("/api/admin/inbox?url=" + encodeURIComponent(video), video)
        }} className="grid gap-2">
          <Label htmlFor="inbox-video">视频链接</Label>
          <div className="flex flex-wrap gap-2">
            <Input id="inbox-video" type="url" required maxLength={2048} className="min-w-52 flex-1" value={url}
              placeholder="YouTube 或哔哩哔哩视频地址" onChange={e => setUrl(e.target.value)} />
            <Button disabled={busy || !url.trim()}>{busy ? "提交中…" : "加入播客"}</Button>
          </div>
        </form>
        {message && <p role="status" className="text-sm">{message}</p>}
        {error && <Alert role="alert"><AlertDescription>{error}</AlertDescription></Alert>}
        <p className="flex flex-wrap gap-4 text-sm underline">
          <a href={(publicOrigin || "") + feed}>订阅固定 RSS</a>
          {publicOrigin !== null && (onBoundOrigin ?
            <a href={prefix + "/inbox/install.user.js"} target="_blank" rel="noopener noreferrer" onClick={beginInstall}>安装油猴脚本</a> :
            <a href={publicOrigin + prefix + "/admin/inbox"}>前往绑定域名安装油猴脚本</a>)}
          <a href={prefix + "/admin/settings#inbox-token-title"}>管理令牌</a>
        </p>
        {publicOriginFailed && <p role="alert" className="text-sm">无法读取绑定域名，刷新后再安装脚本。</p>}
        {pairing === "pending" && <p role="status" className="text-sm">在 Tampermonkey 确认安装后返回此页，即可自动配置。如果未完成，刷新此页一次。</p>}
        {pairing === "ready" && <p role="status" className="text-sm">脚本已配置，可在 YouTube 或 B 站视频页加入播客。</p>}
        {pairing === "failed" && <p role="alert" className="text-sm">配置未完成。请确认后台已登录，再点击「安装油猴脚本」。</p>}
        <p className="break-all text-xs text-muted-foreground">播客客户端订阅地址：{(publicOrigin || location.origin) + feed}</p>
      </CardContent>
    </Card>
    <Card><CardHeader><CardTitle>最近提交</CardTitle><CardDescription>队列每 5 秒刷新；失败后可重试，原因见运行日志。</CardDescription></CardHeader>
      <CardContent>{listError ? <p role="alert">{listError}</p> : items.length === 0 ? <p>尚无提交。</p> :
        <ul className="divide-y">{items.map(item => {
          const failed = item.status === "failed"
          const detailId = "inbox-failure-" + item.id
          return <li key={item.id} className="grid min-w-0 gap-2 py-3 first:pt-0 last:pb-0">
            <div className="flex min-w-0 flex-wrap items-center gap-x-3 gap-y-2 sm:flex-nowrap">
              <a className="min-w-0 flex-[1_1_10rem] text-sm font-medium underline decoration-muted-foreground/40 underline-offset-4 [overflow-wrap:anywhere] hover:decoration-foreground" href={item.source_url} rel="noreferrer" target="_blank">{item.title || item.source_url}</a>
              <div className="ml-auto flex shrink-0 items-center gap-2">
                <Badge className={failed ? "border-destructive/30 text-destructive" : undefined}>{statusLabels[item.status]}</Badge>
                {failed && item.attempt !== undefined && <Button size="sm" variant="outline" className="h-7 px-2.5" aria-describedby={detailId} disabled={busy} onClick={() => retry(item)}>重试</Button>}
              </div>
            </div>
            {failed && <p id={detailId} className="min-w-0 rounded-md bg-muted/60 px-3 py-2 text-sm leading-5 text-pretty text-muted-foreground [overflow-wrap:anywhere]">{failureText[item.failure_code ?? "download_failed"] ?? failureText.download_failed}</p>}
          </li>
        })}</ul>}</CardContent>
    </Card>
  </main>
}
