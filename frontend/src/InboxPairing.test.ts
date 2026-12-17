import { readFileSync } from "node:fs"
import { resolve } from "node:path"
import { afterEach, expect, it, vi } from "vitest"

afterEach(() => sessionStorage.clear())

it("pairs only when a trusted admin tab requested it, then stores the secret only in GM storage", async () => {
  const code = readFileSync(resolve(process.cwd(), "src/anycast.user.js"), "utf8")
    .replace("null /* install-profile */", JSON.stringify({ origin: "https://pod.example:9443", prefix: "/cast" }))
  const host = "https://pod.example:9443"
  const token = "ac1_" + "a".repeat(24) + "_" + "b".repeat(43)
  const fetch = vi.fn(async () => ({ ok: true, json: async () => ({ token }) }))
  const setValue = vi.fn()
  const outbound = vi.fn()
  const run = (href: string) => new Function("location", "GM_getValue", "GM_setValue", "GM_registerMenuCommand", "GM_xmlhttpRequest", "setInterval", "fetch", code)(
    new URL(href), vi.fn(), setValue, vi.fn(), outbound, vi.fn(), fetch)

  run(host + "/cast/admin/inbox")
  expect(fetch).not.toHaveBeenCalled()
  sessionStorage.setItem("anycast:pair-inbox", String(Date.now()))
  run("https://www.youtube.com/watch?v=abcdefghij1")
  expect(fetch).not.toHaveBeenCalled()
  run(host + "/cast/admin/inbox")
  await vi.waitFor(() => expect(setValue).toHaveBeenCalledWith("anycast-inbox", {
    origin: host, prefix: "/cast", token,
  }))
  expect(fetch).toHaveBeenCalledTimes(1)
  expect(fetch).toHaveBeenCalledWith(host + "/cast/api/admin/inbox/tokens", expect.objectContaining({
    method: "POST", mode: "same-origin", redirect: "error", cache: "no-store",
    headers: { "X-AnyCast-Admin": "inbox-tokens" },
  }))
  expect(sessionStorage.getItem("anycast:pair-inbox")).toBeNull()
  expect(JSON.stringify(sessionStorage)).not.toContain(token)
  expect(outbound).not.toHaveBeenCalled()
  run(host + "/cast/admin/inbox")
  expect(fetch).toHaveBeenCalledTimes(1)
})
