import { FormEvent, useEffect, useState } from "react"
import { request } from "@/api"
import { Alert, AlertDescription } from "@/components/ui/alert"
import { Badge } from "@/components/ui/badge"
import { Button } from "@/components/ui/button"
import { Card, CardContent, CardDescription, CardHeader, CardTitle } from "@/components/ui/card"
import { Input } from "@/components/ui/input"
import { Label } from "@/components/ui/label"

const statusLabels = { queued: "排队中", downloading: "下载中", ready: "已发布", failed: "失败" }
type Item = { id: string; source_url: string; title: string; status: keyof typeof statusLabels }

export function Inbox({ goBack }: {goBack: () => void}) {
  const [url, setUrl] = useState(() => new URLSearchParams(location.search).get("url") ?? "")
  const [items, setItems] = useState<Item[]>([])
  const [revision, refresh] = useState(0)
  const [busy, setBusy] = useState(false)
  const [message, setMessage] = useState("")
  const [error, setError] = useState("")
  const [listError, setListError] = useState("")
  useEffect(() => {
    const abort = new AbortController()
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

  async function submit(value: string) {
    setBusy(true); setMessage(""); setError("")
    try {
      const result = await request<Item>("/api/admin/inbox?url=" + encodeURIComponent(value.trim()), {method: "POST"})
      setMessage(result.status === "ready" ? "这一集已在 RSS 中。" :
        result.status === "downloading" ? "这一集正在下载，无需重复添加。" : "已加入下载队列，完成后会自动出现在 RSS 中。")
      setUrl(""); refresh(n => n + 1)
    } catch (e) { setError(e instanceof Error ? e.message : "提交失败") }
    finally { setBusy(false) }
  }

  return <main className="mx-auto grid max-w-3xl gap-5 px-4 py-6">
    <div className="flex items-center justify-between gap-3">
      <h1 className="text-xl font-semibold">视频收件箱</h1>
      <Button variant="outline" onClick={goBack}>返回后台</Button>
    </div>
    <Card>
      <CardHeader><CardTitle>稍后听</CardTitle><CardDescription>粘贴单个视频链接，音频下载完成后会加入同一个播客。</CardDescription></CardHeader>
      <CardContent className="grid gap-4">
        <form onSubmit={(e: FormEvent) => { e.preventDefault(); if (!busy) void submit(url) }} className="grid gap-2">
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
          <a href="/inbox/feed.xml">订阅固定 RSS</a>
          <a href="/inbox/anycast.user.js">安装油猴脚本</a>
        </p>
        <p className="break-all text-xs text-muted-foreground">播客客户端订阅地址：{location.origin}/inbox/feed.xml</p>
      </CardContent>
    </Card>
    <Card><CardHeader><CardTitle>最近提交</CardTitle><CardDescription>队列每 5 秒刷新；失败后可重试，原因见运行日志。</CardDescription></CardHeader>
      <CardContent>{listError ? <p role="alert">{listError}</p> : items.length === 0 ? <p>尚无提交。</p> :
        <ul className="grid gap-3">{items.map(item => <li key={item.id} className="flex flex-wrap items-center gap-2">
          <a className="min-w-0 flex-1 break-all text-sm underline" href={item.source_url} rel="noreferrer" target="_blank">{item.title || item.source_url}</a>
          <Badge>{statusLabels[item.status]}</Badge>
          {item.status === "failed" && <Button size="sm" variant="outline" disabled={busy} onClick={() => void submit(item.source_url)}>重试</Button>}
        </li>)}</ul>}</CardContent>
    </Card>
  </main>
}
