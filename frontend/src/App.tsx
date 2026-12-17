import { useEffect, useState } from "react"

import { Inbox } from "@/Inbox"
import { Dashboard } from "@/Dashboard"
import { PodcastDetail } from "@/PodcastDetail"
import { SettingsPage } from "@/Settings"
import { Login } from "@/Login"

function podcastFromPath(pathname: string): string | null {
  const match = pathname.match(/^\/admin\/podcasts\/([^/]+)\/?$/)
  if (!match) return null
  try {
    return decodeURIComponent(match[1])
  } catch {
    return null
  }
}

export function App() {
  const [inboxOpen, setInboxOpen] = useState(() => window.location.pathname === "/admin/inbox")
  const [podcastName, setPodcastName] = useState(() => podcastFromPath(window.location.pathname))
  const [settingsOpen, setSettingsOpen] = useState(() => window.location.pathname === "/admin/settings")

  useEffect(() => {
    const updateRoute = () => {
      setInboxOpen(window.location.pathname === "/admin/inbox")
      setPodcastName(podcastFromPath(window.location.pathname))
      setSettingsOpen(window.location.pathname === "/admin/settings")
    }
    window.addEventListener("popstate", updateRoute)
    return () => window.removeEventListener("popstate", updateRoute)
  }, [])

  function openPodcast(name: string) {
    window.history.pushState({}, "", `/admin/podcasts/${encodeURIComponent(name)}`)
    setPodcastName(name)
  }

  function openInbox() {
    window.history.pushState({}, "", "/admin/inbox")
    setInboxOpen(true)
  }

  function openSettings() {
    window.history.pushState({}, "", "/admin/settings")
    setSettingsOpen(true)
  }

  function goBack() {
    window.history.pushState({}, "", "/admin")
    setInboxOpen(false)
    setPodcastName(null)
    setSettingsOpen(false)
  }

  return window.location.pathname === "/admin/login" ? (
    <Login />
  ) : inboxOpen ? (
    <Inbox goBack={goBack} />
  ) : settingsOpen ? (
    <SettingsPage goBack={goBack} />
  ) : podcastName ? (
    <PodcastDetail name={podcastName} goBack={goBack} />
  ) : (
    <Dashboard openInbox={openInbox} openPodcast={openPodcast} openSettings={openSettings} />
  )
}
