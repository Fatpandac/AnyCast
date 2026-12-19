import { readFileSync } from "node:fs"
import { resolve } from "node:path"
import { expect, it, vi } from "vitest"

it("shows a single quick-add button on direct video pages and removes it on SPA navigation", () => {
  const code = readFileSync(resolve(process.cwd(), "../scripts/anycast.user.js"), "utf8")
  let tick = () => {}
  const loc = { href: "https://www.youtube.com/watch?v=abcdefghij1" }
  const getValue = vi.fn()
  const request = vi.fn()
  new Function("location", "GM_getValue", "GM_registerMenuCommand", "GM_xmlhttpRequest", "setInterval", code)(
    loc, getValue, vi.fn(), request, (fn: () => void) => { tick = fn })
  expect(document.querySelectorAll("#anycast-inbox-button")).toHaveLength(1)
  tick()
  loc.href = "https://www.bilibili.com/video/BV1xx411c7mD/?p=2"
  tick()
  expect(document.querySelectorAll("#anycast-inbox-button")).toHaveLength(1)
  loc.href = "https://www.bilibili.com/"
  tick()
  expect(document.querySelector("#anycast-inbox-button")).toBeNull()
  expect(request).not.toHaveBeenCalled()
})
