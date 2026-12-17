import { cleanup, fireEvent, render, screen, waitFor, within } from "@testing-library/react"
import { afterEach, expect, it, vi } from "vitest"
import { Inbox } from "./Inbox"

afterEach(() => { cleanup(); vi.unstubAllGlobals() })

it("retries only the displayed failed attempt and stops showing the button before the next poll resolves", async () => {
  const key = "yt-abcdefghij1"
  const source = "https://www.youtube.com/watch?v=abcdefghij1"
  const item = { id: key, source_url: source, title: "失败样片", status: "failed", attempt: 3, failure_code: "youtube_cookie_expired" }
  let polls = 0
  const fetch = vi.fn(async (path: string, options?: RequestInit) => {
    if (path === "/api/admin/inbox") {
      if (++polls > 1) return new Promise(() => {})
      return { ok: true, json: async () => ({ items: [item, { ...item, id: "active", title: "下载样片", status: "downloading" }] }) }
    }
    if (options?.method === "POST") return { ok: true, json: async () => ({ ...item, status: "queued", failure_code: "" }) }
    return { ok: true, json: async () => ({ public_origin: "" }) }
  })
  vi.stubGlobal("fetch", fetch)
  render(<Inbox goBack={() => {}} />)
  const button = await screen.findByRole("button", { name: "重试" })
  expect(screen.getAllByRole("button", { name: "重试" })).toHaveLength(1)
  expect(screen.getByText("下载中")).toBeInTheDocument()
  const error = screen.getByText(/HTTP 403.*Cookie/)
  const failedRow = screen.getByRole("link", { name: "失败样片" }).closest("li")
  const runningRow = screen.getByRole("link", { name: "下载样片" }).closest("li")
  expect(failedRow?.firstElementChild).toContainElement(button)
  expect(failedRow?.firstElementChild).toContainElement(screen.getByText("下载失败"))
  expect(failedRow?.firstElementChild).toContainElement(screen.getByRole("link", { name: "失败样片" }))
  expect(error.parentElement).toBe(failedRow)
  expect(error.id).not.toBe("")
  expect(button).toHaveAccessibleDescription(error.textContent ?? "")
  expect(within(runningRow!).queryByRole("button", { name: "重试" })).toBeNull()
  fireEvent.click(button)
  fireEvent.click(button)
  await waitFor(() => expect(screen.queryByRole("button", { name: "重试" })).toBeNull())
  expect(screen.getByText("排队中")).toBeInTheDocument()
  expect(screen.queryByText(/HTTP 403.*Cookie/)).toBeNull()
  expect(fetch.mock.calls.filter(([, options]) => options?.method === "POST")).toEqual([
    ["/api/admin/inbox/" + key + "/retry?attempt=3", expect.objectContaining({ method: "POST" })],
  ])
})
