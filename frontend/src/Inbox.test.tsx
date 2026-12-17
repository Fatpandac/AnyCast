import { cleanup, fireEvent, render, screen, waitFor } from "@testing-library/react"
import { afterEach, expect, it, vi } from "vitest"
import { App } from "./App"

afterEach(() => { cleanup(); vi.unstubAllGlobals(); history.replaceState({}, "", "/admin") })

it("opens the inbox from the dashboard and submits a video to its fixed feed", async () => {
  const url = "https://youtu.be/abcdefghij1"
  const fetch = vi.fn(async (path: string, options?: RequestInit) => ({ ok: true, json: async () =>
    path === "/api/admin/podcasts" ? { podcasts: [], uses_default_password: false } :
    options?.method === "POST" ? { id: "yt-abcdefghij1", source_url: url, status: "queued" } :
    path === "/api/admin/inbox" ? { items: [] } : {} }))
  vi.stubGlobal("fetch", fetch)
  render(<App />)
  fireEvent.click(await screen.findByRole("link", {name: "视频收件箱"}))
  expect(await screen.findByRole("link", {name: "订阅固定 RSS"})).toHaveAttribute("href", "/inbox/feed.xml")
  fireEvent.change(screen.getByLabelText("视频链接"), { target: { value: url } })
  fireEvent.click(screen.getByRole("button", {name: "加入播客"}))
  await waitFor(() => expect(fetch).toHaveBeenCalledWith(
    "/api/admin/inbox?url=" + encodeURIComponent(url), expect.objectContaining({method: "POST"})))
  expect(await screen.findByText(/已加入下载队列/)).toBeInTheDocument()
})
