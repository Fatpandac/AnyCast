import { cleanup, fireEvent, render, screen, waitFor } from "@testing-library/react"
import { afterEach, expect, it, vi } from "vitest"
import { App } from "./App"

afterEach(() => { cleanup(); vi.unstubAllGlobals(); history.replaceState({}, "", "/admin") })

const publicOrigin = "https://pod.example:8443"

it("takes a LAN administrator to the bound site to install scripts without starting local pairing", async () => {
  history.replaceState({}, "", "/admin/inbox")
  const fetch = vi.fn(async (path: string) => ({ ok: true, json: async () =>
    path === "/api/public-origin" ? { public_origin: publicOrigin } : { items: [] } }))
  vi.stubGlobal("fetch", fetch)
  render(<App />)
  const install = await screen.findByRole("link", { name: "前往绑定域名安装油猴脚本" })
  expect(install).toHaveAttribute("href", publicOrigin + "/admin/inbox")
  expect(screen.getByRole("link", { name: "订阅固定 RSS" })).toHaveAttribute("href", publicOrigin + "/inbox/feed.xml")
  expect(sessionStorage.getItem("anycast:pair-inbox")).toBeNull()
})

it("guides LAN logins to the configured WebAuthn origin and preserves the inbox destination", async () => {
  history.replaceState({}, "", "/admin/login?next=inbox")
  const fetch = vi.fn(async () => ({ ok: true, json: async () => ({ public_origin: publicOrigin }) }))
  vi.stubGlobal("fetch", fetch)
  render(<App />)
  const link = await screen.findByRole("link", { name: "前往绑定域名使用 Passkey" })
  expect(link).toHaveAttribute("href", publicOrigin + "/admin/login?next=inbox")
  expect(screen.queryByRole("button", { name: "使用 Passkey 登录" })).toBeNull()
  expect(screen.getByRole("link", { name: "使用密码登录" })).toHaveAttribute("href", "/admin/basic?next=inbox")
  expect(fetch).not.toHaveBeenCalledWith("/api/admin/passkeys/login/options", expect.anything())
})

it("uses one binding input for the public HTTPS domain in security settings", async () => {
  history.replaceState({}, "", "/admin/settings")
  const fetch = vi.fn(async (path: string, options?: RequestInit) => ({ ok: true, json: async () =>
    path === "/api/admin/settings" ? { server: { host: "127.0.0.1", port: 8001 }, youtube: {}, admin: {} } :
    options?.method === "PUT" ? { passkey_origin: publicOrigin, passkey_count: 0 } : { lines: [] } }))
  vi.stubGlobal("fetch", fetch)
  render(<App />)
  const input = await screen.findByLabelText("绑定域名")
  fireEvent.change(input, { target: { value: publicOrigin } })
  fireEvent.click(screen.getByRole("button", { name: "保存绑定域名" }))
  await waitFor(() => expect(fetch).toHaveBeenCalledWith("/api/admin/settings/public-origin", expect.objectContaining({ method: "PUT" })))
  expect(screen.queryByLabelText("Passkey 登录域名")).not.toBeInTheDocument()
})
