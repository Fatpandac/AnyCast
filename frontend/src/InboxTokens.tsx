import { useEffect, useState } from "react"
import { request } from "@/api"
import { Alert, AlertDescription } from "@/components/ui/alert"
import { Button } from "@/components/ui/button"
import { Dialog, DialogClose, DialogContent, DialogDescription, DialogHeader, DialogTitle, DialogTrigger } from "@/components/ui/dialog"

type Token = { id: string; created_at: string }
type TokenList = { items: Token[]; legacy_env_enabled: boolean }

const api = "/api/admin/inbox/tokens"

export function InboxTokens() {
  const [data, setData] = useState<TokenList | null>(null)
  const [selected, setSelected] = useState("")
  const [busy, setBusy] = useState(false)
  const [message, setMessage] = useState("")
  const [error, setError] = useState("")

  useEffect(() => {
    const abort = new AbortController()
    request<TokenList>(api, { cache: "no-store", signal: abort.signal }).then(result => {
      if (!Array.isArray(result?.items)) throw new Error("读取令牌失败，请刷新页面")
      setData(result)
    }).catch(e => {
      if (!abort.signal.aborted) setError(e instanceof Error ? e.message : "读取令牌失败")
    })
    return () => abort.abort()
  }, [])

  async function revoke(id: string) {
    setBusy(true); setError(""); setMessage("")
    try {
      const response = await fetch(api + "/" + encodeURIComponent(id), {
        method: "DELETE",
        credentials: "same-origin",
        headers: { "X-AnyCast-Admin": "inbox-tokens" },
      })
      if (!response.ok) {
        const body = await response.json().catch(() => null)
        throw new Error(body?.detail || "注销失败，请重试")
      }
      setData(current => current ? { ...current, items: current.items.filter(item => item.id !== id) } : current)
      setSelected("")
      setMessage("令牌已注销。原脚本不能再提交视频，已入队的视频不受影响。")
    } catch (e) { setError(e instanceof Error ? e.message : "注销失败，请重试") }
    finally { setBusy(false) }
  }

  return <section aria-labelledby="inbox-token-title" className="grid gap-3 border-t py-4">
    <div>
      <h3 id="inbox-token-title" className="font-medium">收件箱令牌</h3>
      <p className="text-sm text-muted-foreground">配对油猴脚本时自动生成，只能提交视频，不能管理后台。</p>
    </div>
    {error && !selected && <p aria-live="polite" className="text-sm text-destructive">{error}</p>}
    {message && <Alert role="status"><AlertDescription>{message}</AlertDescription></Alert>}
    {!data && !error && <p className="text-sm text-muted-foreground">正在读取令牌…</p>}
    {data && (data.items.length === 0 ?
      <div className="flex flex-wrap items-center justify-between gap-3">
        <p className="text-sm text-muted-foreground">暂无令牌。安装脚本后会自动生成。</p>
        <Button asChild variant="outline"><a href="/admin/inbox">前往视频收件箱</a></Button>
      </div> :
      <ul className="divide-y border-y">
        {data.items.map(item => <li key={item.id} className="flex flex-wrap items-center justify-between gap-3 py-3">
          <div className="min-w-0 space-y-1">
            <p className="text-sm font-medium">油猴脚本 · {item.id.slice(-8)}</p>
            <p className="text-sm text-muted-foreground">生成于 <time dateTime={item.created_at}>{new Date(item.created_at).toLocaleString("zh-CN", { hour12: false })}</time></p>
          </div>
          <Dialog open={selected === item.id} onOpenChange={open => {
            if (busy) return
            setSelected(open ? item.id : "")
            setMessage(""); setError("")
          }}>
            <DialogTrigger asChild><Button type="button" variant="outline">注销</Button></DialogTrigger>
            <DialogContent className="max-w-md">
              <DialogHeader>
                <DialogTitle>注销收件箱令牌</DialogTitle>
                <DialogDescription>注销后，此脚本将无法继续提交视频。已入队的视频不受影响。</DialogDescription>
              </DialogHeader>
              {selected === item.id && error && <Alert className="border-destructive/40 bg-destructive/5 text-destructive"><AlertDescription>{error}</AlertDescription></Alert>}
              <div className="flex flex-wrap justify-end gap-2">
                <DialogClose asChild><Button type="button" variant="outline" disabled={busy}>取消</Button></DialogClose>
                <Button type="button" variant="destructive" disabled={busy} onClick={() => void revoke(item.id)}>{busy ? "正在注销…" : "确认注销"}</Button>
              </div>
            </DialogContent>
          </Dialog>
        </li>)}
      </ul>)}
    {data?.legacy_env_enabled &&
      <p className="break-words text-sm text-muted-foreground">旧版环境变量 <code>ANYCAST_INBOX_TOKEN</code> 已启用。要注销旧令牌，请移除或更换环境变量后重启服务。</p>}
  </section>
}
