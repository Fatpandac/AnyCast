import { cleanup, fireEvent, render, screen, waitFor, within } from "@testing-library/react"
import { afterEach, expect, it, vi } from "vitest"
import { App } from "./App"

afterEach(() => { cleanup(); vi.unstubAllGlobals(); sessionStorage.clear(); history.replaceState({}, "", "/admin") })

it("opens the one-click installer and marks only this tab for pairing", async () => {
  history.replaceState({}, "", "/admin/inbox")
  const fetch = vi.fn(async () => ({ ok: true, json: async () => ({ items: [] }) }))
  vi.stubGlobal("fetch", fetch)
  render(<App />)
  const install = await screen.findByRole("link", { name: "安装油猴脚本" })
  expect(install).toHaveAttribute("href", "/inbox/install.user.js")
  expect(install).toHaveAttribute("target", "_blank")
  fireEvent.click(install)
  expect(Number(sessionStorage.getItem("anycast:pair-inbox"))).toBeGreaterThan(0)
})

it("shows managed creation times and revokes a single submission token in settings", async () => {
  history.replaceState({}, "", "/admin/settings")
  let items = [{ id: "0123456789abcdef01234567", created_at: "2026-12-17T13:30:00Z" }]
  const fetch = vi.fn(async (path: string, options?: RequestInit) => {
    if (path === "/api/admin/inbox/tokens/" + items[0]?.id && options?.method === "DELETE") {
      items = []
      return { ok: true, status: 204, json: async () => ({}) }
    }
    return { ok: true, json: async () =>
      path === "/api/admin/inbox/tokens" ? { items, legacy_env_enabled: true } :
      path === "/api/admin/settings" ? { server: { host: "127.0.0.1", port: 8001 }, youtube: {}, admin: {} } :
      path.startsWith("/api/admin/logs") ? { lines: [] } : {} }
  })
  vi.stubGlobal("fetch", fetch)
  render(<App />)
  const heading = await screen.findByRole("heading", { name: "收件箱令牌" })
  expect(within(screen.getByRole("region", { name: "安全设置" })).getByRole("heading", { name: "收件箱令牌" })).toBe(heading)
  await screen.findByText(/油猴脚本 ·/)
  expect(document.querySelector("time")).toHaveAttribute("datetime", "2026-12-17T13:30:00Z")
  expect(screen.getByText(/ANYCAST_INBOX_TOKEN/)).toBeInTheDocument()
  fireEvent.click(screen.getByRole("button", { name: "注销" }))
  const dialog = await screen.findByRole("dialog", { name: "注销收件箱令牌" })
  expect(within(dialog).getByText(/已入队的视频不受影响/)).toBeInTheDocument()
  fireEvent.click(within(dialog).getByRole("button", { name: "取消" }))
  expect(screen.queryByRole("dialog")).toBeNull()
  expect(fetch.mock.calls.some(([, options]) => options?.method === "DELETE")).toBe(false)
  fireEvent.click(screen.getByRole("button", { name: "注销" }))
  fireEvent.click(within(await screen.findByRole("dialog", { name: "注销收件箱令牌" })).getByRole("button", { name: "确认注销" }))
  await waitFor(() => expect(screen.queryByRole("button", { name: "注销" })).toBeNull())
  expect(screen.getByRole("link", { name: "前往视频收件箱" })).toHaveAttribute("href", "/admin/inbox")
  expect(fetch).toHaveBeenCalledWith("/api/admin/inbox/tokens/0123456789abcdef01234567",
    expect.objectContaining({ method: "DELETE" }))
})
