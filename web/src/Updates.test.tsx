import { act, cleanup, fireEvent, render, screen, waitFor } from "@testing-library/react"
import { afterEach, beforeEach, expect, it, vi } from "vitest"

import { ApplicationUpdates } from "./Updates"
import { checkApplicationUpdate, getUpdateStatus, installApplicationUpdate, type UpdateStatus } from "./api"

vi.mock("./api", () => ({ getUpdateStatus: vi.fn(), checkApplicationUpdate: vi.fn(), installApplicationUpdate: vi.fn() }))

const sha = "b".repeat(40)
const idle: UpdateStatus = {
  current_version: "20261219-082038", current_sha: "a".repeat(40), latest_version: "20261219-082038", latest_sha: "a".repeat(40),
  latest_message: "", checked_at: "2026-12-19T00:00:00Z", update_available: false, can_update: false, reason: "", error: "", phase: "idle", target: "", message: "",
}
const available: UpdateStatus = { ...idle, latest_version: "20261220-103025", latest_sha: sha, latest_message: "bbbbbbb · 2026-12-20\nFix downloads", update_available: true, can_update: true }
let poll: () => void

beforeEach(() => {
  vi.mocked(getUpdateStatus).mockResolvedValue(idle)
  const nativeInterval = window.setInterval.bind(window)
  vi.spyOn(window, "setInterval").mockImplementation((callback, delay) => {
    if (delay !== 2000) return nativeInterval(callback, delay) as unknown as ReturnType<typeof setInterval>
    poll = callback as () => void
    return 1 as unknown as ReturnType<typeof setInterval>
  })
})
afterEach(() => { cleanup(); vi.restoreAllMocks(); vi.resetAllMocks() })

it("checks for a release and shows its version, commit and notes", async () => {
  vi.mocked(checkApplicationUpdate).mockResolvedValue(available)
  render(<ApplicationUpdates />)
  expect(await screen.findByText("已是最新版本")).toBeInTheDocument()
  fireEvent.click(screen.getByRole("button", { name: "检查更新" }))
  expect(await screen.findByRole("region", { name: "待更新提交说明" })).toHaveTextContent("Fix downloads")
  expect(screen.getByText("20261220-103025")).toBeInTheDocument()
  expect(screen.getByRole("link", { name: sha.slice(0, 7) })).toHaveAttribute("href", `https://github.com/Fatpandac/AnyCast/commit/${sha}`)
  expect(screen.getByRole("button", { name: "更新并重启" })).toBeEnabled()
})

it("confirms, then reconnects until the new version is running", async () => {
  vi.mocked(getUpdateStatus).mockResolvedValue(available)
  vi.mocked(installApplicationUpdate).mockResolvedValue({ ...available, phase: "downloading", target: "20261220-103025", can_update: false })
  const confirm = vi.spyOn(window, "confirm").mockReturnValue(false)
  render(<ApplicationUpdates />)
  fireEvent.click(await screen.findByRole("button", { name: "更新并重启" }))
  expect(installApplicationUpdate).not.toHaveBeenCalled()
  confirm.mockReturnValue(true)
  fireEvent.click(screen.getByRole("button", { name: "更新并重启" }))
  await waitFor(() => expect(installApplicationUpdate).toHaveBeenCalledWith("20261220-103025"))
  expect(await screen.findByText("下载并校验新版本")).toBeInTheDocument()
  expect(screen.getByRole("button", { name: "检查更新" })).toBeDisabled()
  vi.mocked(getUpdateStatus).mockRejectedValueOnce(new Error("Failed to fetch"))
  await act(async () => { poll() })
  expect(await screen.findByText(/正在等待服务恢复/)).toBeInTheDocument()
  vi.mocked(getUpdateStatus).mockResolvedValue({ ...idle, current_version: "20261220-103025", latest_version: "20261220-103025" })
  await act(async () => { poll() })
  expect(await screen.findByText("更新成功，已运行 20261220-103025")).toBeInTheDocument()
})

it("shows a failed install and keeps the old version usable", async () => {
  vi.mocked(getUpdateStatus).mockResolvedValue(available)
  vi.mocked(installApplicationUpdate).mockResolvedValue({ ...available, phase: "downloading", target: "20261220-103025" })
  vi.spyOn(window, "confirm").mockReturnValue(true)
  render(<ApplicationUpdates />)
  fireEvent.click(await screen.findByRole("button", { name: "更新并重启" }))
  await screen.findByText("下载并校验新版本")
  vi.mocked(getUpdateStatus).mockResolvedValue({ ...available, phase: "failed", message: "更新失败，仍在运行原版本：安装包 SHA-256 校验失败" })
  await act(async () => { poll() })
  expect(screen.getByRole("alert")).toHaveTextContent("SHA-256 校验失败")
  expect(screen.getByRole("button", { name: "检查更新" })).toBeEnabled()
})

it("explains why a dev build cannot update and shows check errors", async () => {
  vi.mocked(getUpdateStatus).mockResolvedValue({ ...available, current_version: "dev", update_available: false, can_update: false, reason: "本地开发构建不支持在线更新" })
  vi.mocked(checkApplicationUpdate).mockRejectedValueOnce(new Error("GitHub 连接超时"))
  render(<ApplicationUpdates />)
  expect(await screen.findByText("本地开发构建不支持在线更新")).toBeInTheDocument()
  expect(screen.queryByRole("button", { name: "更新并重启" })).not.toBeInTheDocument()
  fireEvent.click(screen.getByRole("button", { name: "检查更新" }))
  expect(await screen.findByRole("alert")).toHaveTextContent("GitHub 连接超时")
})

it("stops polling after a long disconnect", async () => {
  vi.mocked(getUpdateStatus).mockResolvedValueOnce({ ...available, phase: "restarting", target: "20261220-103025" })
  render(<ApplicationUpdates />)
  await screen.findByText("重启中")
  vi.mocked(getUpdateStatus).mockRejectedValue(new Error("offline"))
  for (let i = 0; i < 91; i++) await act(async () => { poll() })
  expect(await screen.findByRole("alert")).toHaveTextContent(/重连超时/)
  expect(screen.getByRole("button", { name: "检查更新" })).toBeEnabled()
})
