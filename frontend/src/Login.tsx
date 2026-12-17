import { useState } from "react"
import { loginPasskey } from "@/passkeys"
import { usePublicOrigin } from "@/publicOrigin"
import { Alert, AlertDescription } from "@/components/ui/alert"
import { Button } from "@/components/ui/button"

export function Login() {
  const [error, setError] = useState("")
  const [busy, setBusy] = useState(false)
  const { origin, failed } = usePublicOrigin()
  const inbox = new URLSearchParams(window.location.search).get("next") === "inbox"
  const next = inbox ? "?next=inbox" : ""
  const offDomain = origin && origin !== window.location.origin

  async function login() {
    if (origin === null || offDomain) return
    setError("")
    setBusy(true)
    try {
      await loginPasskey()
      window.location.assign(inbox ? "/admin/inbox" : "/admin")
    } catch (reason) {
      setError(reason instanceof Error ? reason.message : "Passkey 登录失败")
      setBusy(false)
    }
  }

  return <main className="mx-auto grid min-h-screen max-w-sm content-center gap-5 px-4">
    <h1 className="text-2xl font-semibold">AnyCast 管理后台</h1>
    {error && <Alert role="alert"><AlertDescription>{error}</AlertDescription></Alert>}
    {failed && <Alert role="alert"><AlertDescription>无法读取绑定域名，请使用密码登录或刷新页面。</AlertDescription></Alert>}
    {offDomain ? <Button asChild><a href={origin + "/admin/login" + next}>前往绑定域名使用 Passkey</a></Button> :
      <Button disabled={origin === null || busy || !("credentials" in navigator)} onClick={() => void login()}>使用 Passkey 登录</Button>}
    <a href={"/admin/basic" + next} className="text-center text-sm underline">使用密码登录</a>
  </main>
}
