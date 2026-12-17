// ==UserScript==
// @name         AnyCast · 加入播客
// @namespace    https://github.com/Fatpandac/AnyCast
// @version      1.2.0
// @description  将当前 YouTube 或哔哩哔哩视频加入自己部署的 AnyCast 播客。
// @match        https://www.youtube.com/*
// @match        https://m.youtube.com/*
// @match        https://music.youtube.com/*
// @match        https://www.bilibili.com/*
// @match        https://m.bilibili.com/*
// @grant        GM_getValue
// @grant        GM_setValue
// @grant        GM_registerMenuCommand
// @grant        GM_xmlhttpRequest
// @connect      *
// @run-at       document-idle
// @sandbox      DOM
// @noframes
// ==/UserScript==

(() => {
  "use strict";
  // The deployment host varies per installation. Only send requests to the origin explicitly configured here.
  const storage = "anycast-inbox";
  const buttonId = "anycast-inbox-button";
  const profile = null /* install-profile */;
  const pairKey = "anycast:pair-inbox";
  const pairStatusKey = "anycast:pair-inbox-status";

  async function pairInstallation() {
    const currentUrl = new URL(location.href);
    if (!profile || currentUrl.origin !== profile.origin ||
        currentUrl.pathname !== profile.prefix + "/admin/inbox") return;
    const started = Number(sessionStorage.getItem(pairKey));
    const elapsed = Date.now() - started;
    if (!started || elapsed < 0 || elapsed > 10 * 60 * 1000) return;
    sessionStorage.removeItem(pairKey);
    let status = "failed";
    try {
      const response = await fetch(profile.origin + profile.prefix + "/api/admin/inbox/tokens", {
        method: "POST", mode: "same-origin", credentials: "same-origin",
        cache: "no-store", redirect: "error", headers: { "X-AnyCast-Admin": "inbox-tokens" },
      });
      if (!response.ok) throw Error();
      const { token } = await response.json();
      if (typeof token !== "string" || !/^ac1_[0-9a-f]{24}_[A-Za-z0-9_-]{43}$/.test(token)) throw Error();
      GM_setValue(storage, { ...profile, token });
      status = "ready";
    } catch {}
    sessionStorage.setItem(pairStatusKey, status);
    window.dispatchEvent(new Event("anycast:inbox-pairing"));
  }

  let current = "";
  let button;

  function settings() {
    const old = GM_getValue(storage, null);
    const input = prompt("你的 AnyCast 服务地址（HTTPS，或本机 HTTP）", old?.origin || "");
    if (!input) return null;
    let origin;
    try {
      const u = new URL(input);
      const local = ["localhost", "127.0.0.1", "[::1]"].includes(u.hostname);
      if (!(u.protocol === "https:" || (local && u.protocol === "http:")) ||
          u.username || u.password || u.pathname !== "/" || u.search || u.hash) throw Error();
      origin = u.origin;
    } catch { alert("请输入服务根地址，例如 https://pod.example.com"); return null; }
    const token = prompt("请输入该服务的 ANYCAST_INBOX_TOKEN（不是后台密码）");
    if (!token || token.trim().length < 32) return null;
    const value = { origin, token: token.trim() };
    GM_setValue(storage, value);
    return value;
  }
  function openInbox() {
    const site = profile || GM_getValue(storage, null);
    if (site) window.open(site.origin + (site.prefix || "") + "/admin/inbox", "_blank", "noopener,noreferrer");
  }
  GM_registerMenuCommand("打开视频收件箱", openInbox);
  if (!profile) GM_registerMenuCommand("配置 AnyCast 服务与收件箱令牌", settings);
  else void pairInstallation();

  function videoLink() {
    const u = new URL(location.href);
    if (["www.youtube.com", "m.youtube.com", "music.youtube.com"].includes(u.hostname)) {
      const id = u.pathname === "/watch" ? u.searchParams.get("v") :
        u.pathname.match(/^\/(?:shorts|live)\/([\w-]{11})\/?$/)?.[1];
      return id && /^[\w-]{11}$/.test(id) ? "https://www.youtube.com/watch?v=" + id : "";
    }
    if (!["www.bilibili.com", "m.bilibili.com"].includes(u.hostname)) return "";
    const id = u.pathname.match(/^\/video\/(BV[0-9A-Za-z]{10}|av[1-9][0-9]{0,17})\/?$/)?.[1];
    const part = u.searchParams.get("p") || "1";
    return id && /^[1-9][0-9]{0,4}$/.test(part) ? "https://www.bilibili.com/video/" + id + "/?p=" + part : "";
  }

  function send(link, el) {
    const config = GM_getValue(storage, null) || (profile ? null : settings());
    if (profile && (!config || config.origin !== profile.origin || (config.prefix || "") !== profile.prefix)) {
      openInbox();
      return;
    }
    if (!config) return;
    el.disabled = true;
    el.textContent = "正在提交…";
    const update = (text) => {
      if (current !== link || el !== button) return;
      el.textContent = text; el.disabled = false;
    };
    GM_xmlhttpRequest({
      method: "POST",
      url: config.origin + (config.prefix || "") + "/api/inbox/add?url=" + encodeURIComponent(link),
      headers: { Authorization: "Bearer " + config.token },
      anonymous: true, redirect: "error", fetch: true, timeout: 15000,
      onload: res => {
        if (res.status === 202) {
          let data;
          try { data = JSON.parse(res.responseText); } catch { update("响应无效，重试"); return; }
          update(({queued: "已加入队列", downloading: "正在下载", ready: "已在播客中"})[data.status] || "已提交");
        } else if (res.status === 401) update(profile ? "令牌已注销，请在后台重新安装" : "令牌无效，请在脚本菜单配置");
        else update("提交失败 (" + res.status + ")，重试");
      },
      onerror: () => update("连接失败，重试"),
      ontimeout: () => update("请求超时，重试"),
    });
  }

  function sync() {
    const link = videoLink();
    if (link === current && (!link || button?.isConnected)) return;
    button?.remove(); button = undefined; current = link;
    if (!link || !document.body) return;
    const el = document.createElement("button");
    button = el;
    el.type = "button"; el.id = buttonId; el.textContent = "＋ 加入播客";
    el.setAttribute("aria-label", "将此视频加入 AnyCast 播客");
    el.style.cssText = "position:fixed;right:18px;bottom:72px;z-index:2147483646;padding:10px 16px;border:0;border-radius:20px;background:#162c37;color:white;font:600 14px system-ui;cursor:pointer;box-shadow:0 2px 8px #0003";
    el.addEventListener("click", event => {
      if (!event.isTrusted || el.disabled) return;
      const active = videoLink();
      if (active) send(active, el);
    });
    document.body.append(el);
  }
  sync();
  window.addEventListener("popstate", sync);
  window.addEventListener("yt-navigate-finish", sync);
  setInterval(sync, 1000);
})();
