import { useEffect, useRef, useState } from "react"
import { Download, LoaderCircle, RefreshCw } from "lucide-react"

import { checkApplicationUpdate, getUpdateStatus, installApplicationUpdate, type UpdateStatus } from "@/api"
import { Alert, AlertDescription } from "@/components/ui/alert"
import { Button } from "@/components/ui/button"

const phases: Record<string, string> = { downloading: "下载并校验新版本", restarting: "重启中" }

function message(reason: unknown, fallback: string) {
  return reason instanceof Error ? reason.message : fallback
}

function commitLink(sha: string | null | undefined) {
  return sha ? <a href={`https://github.com/Fatpandac/AnyCast/commit/${sha}`} target="_blank" rel="noreferrer" className="font-mono text-primary underline underline-offset-4">{sha.slice(0, 7)}</a> : null
}

export function ApplicationUpdates() {
  const [status, setStatus] = useState<UpdateStatus | null>(null)
  const [checking, setChecking] = useState(false)
  const [error, setError] = useState("")
  // Version being installed; polling runs only while it is set.
  const [target, setTarget] = useState("")
  const [reconnecting, setReconnecting] = useState(false)
  const [installed, setInstalled] = useState("")
  const inFlight = useRef(false)

  useEffect(() => {
    getUpdateStatus().then((next) => {
      setStatus(next)
      if (phases[next.phase]) setTarget(next.target)
    }, (reason) => setError(message(reason, "无法读取应用更新状态")))
  }, [])

  useEffect(() => {
    if (!target) return
    let attempts = 0
    const timer = window.setInterval(async () => {
      if (inFlight.current) return
      if (++attempts > 90) {
        window.clearInterval(timer)
        setTarget("")
        setReconnecting(false)
        setError("重连超时，请检查服务器运行日志后再手动检查更新。")
        return
      }
      inFlight.current = true
      try {
        const next = await getUpdateStatus()
        setStatus(next)
        setReconnecting(false)
        if (next.current_version === target) { setTarget(""); setInstalled(target) }
        else if (next.phase === "failed") { setTarget(""); setError(next.message || "更新失败") }
      } catch {
        setReconnecting(true)
      } finally {
        inFlight.current = false
      }
    }, 2000)
    return () => window.clearInterval(timer)
  }, [target])

  async function check() {
    setChecking(true)
    setError("")
    try {
      setStatus(await checkApplicationUpdate())
    } catch (reason) {
      setError(message(reason, "检查更新失败"))
    } finally {
      setChecking(false)
    }
  }

  async function install() {
    const version = status?.latest_version
    if (!version || !window.confirm(`更新到 ${version} 并重启？服务会短暂中断，进行中的下载会在重启后继续；配置、数据库和音频不受影响。`)) return
    setError("")
    setInstalled("")
    try {
      setStatus(await installApplicationUpdate(version))
      setTarget(version)
    } catch (reason) {
      if (reason && typeof reason === "object" && "status" in reason) setError(message(reason, "提交更新失败"))
      else { setTarget(version); setReconnecting(true) } // A lost response may still mean the install started.
    }
  }

  const busy = Boolean(target)
  const failure = error || status?.error || (status?.phase === "failed" ? status.message : "")
  return <section aria-labelledby="application-updates-title" className="grid min-w-0 gap-4 border-t py-4">
    <div className="flex flex-wrap items-start justify-between gap-3">
      <div className="space-y-1">
        <h2 id="application-updates-title" className="text-lg font-semibold">应用更新</h2>
        <p className="text-sm text-muted-foreground">跟随 GitHub Release，每小时检查一次；仅在确认后安装。</p>
      </div>
      <Button type="button" size="sm" variant="outline" disabled={checking || busy} onClick={() => void check()}>{checking ? <LoaderCircle className="animate-spin" /> : <RefreshCw />}检查更新</Button>
    </div>
    <dl className="grid gap-4 rounded-lg border bg-card p-4 sm:grid-cols-2">
      <div className="space-y-1"><dt className="text-sm text-muted-foreground">当前版本</dt><dd className="flex flex-wrap gap-2"><span className="font-mono">{status?.current_version ?? "未知"}</span>{commitLink(status?.current_sha)}</dd></div>
      <div className="space-y-1"><dt className="text-sm text-muted-foreground">最新版本</dt><dd className="flex flex-wrap gap-2">{status?.latest_version ? <><span className="font-mono">{status.latest_version}</span>{commitLink(status.latest_sha)}</> : "尚未检查"}</dd></div>
      {status?.update_available && status.latest_message && <div className="min-w-0 space-y-1 sm:col-span-2">
        <dt className="text-sm text-muted-foreground">待更新提交说明</dt>
        <dd role="region" aria-label="待更新提交说明" tabIndex={0} className="max-h-80 overflow-y-auto whitespace-pre-wrap break-words rounded-sm text-sm leading-relaxed focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring">{status.latest_message}</dd>
      </div>}
    </dl>
    {failure && <Alert role="alert" className="border-destructive/40 bg-destructive/5 text-destructive"><AlertDescription>{failure}</AlertDescription></Alert>}
    <div aria-live="polite" className="space-y-2 text-sm">
      {busy && <p className="flex items-center gap-2"><LoaderCircle className="size-4 shrink-0 animate-spin" />{phases[status?.phase ?? ""] ?? "重启中"}</p>}
      {reconnecting && <p className="text-muted-foreground">服务暂时断开，正在等待服务恢复并核对运行版本…</p>}
      {installed && <p className="text-emerald-700">更新成功，已运行 {installed}</p>}
      {!failure && !busy && !installed && status?.latest_version && !status.update_available && status.current_version !== "dev" && <p>已是最新版本</p>}
      {status?.reason && <p className="break-words text-muted-foreground">{status.reason}</p>}
    </div>
    {status?.update_available && <div className="flex flex-wrap items-center justify-between gap-3">
      <p className="text-sm text-muted-foreground">下载对应平台的安装包，校验 SHA-256 后替换程序并重启；旧版本保留为 anycast.previous。</p>
      <Button type="button" disabled={!status.can_update || checking || busy} onClick={() => void install()}><Download />更新并重启</Button>
    </div>}
    <p className="text-xs text-muted-foreground">最近检查：{status?.checked_at ? new Date(status.checked_at).toLocaleString() : "尚未检查"}</p>
  </section>
}
