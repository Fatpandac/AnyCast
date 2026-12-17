# -*- coding: utf-8 -*-
"""Persistent single-video inbox, independent of named playlist subscriptions."""
from __future__ import annotations

import asyncio
import logging
import os
import re
import secrets
from contextlib import closing
from datetime import datetime, timezone
from pathlib import Path
from urllib.parse import parse_qs, urlsplit

from fastapi import APIRouter, Depends, HTTPException, Query, Request, Response
from fastapi.responses import FileResponse
from feedgen.feed import FeedGenerator

from src import database, downloader
from src.admin import check_admin_request_origin, require_admin

log = logging.getLogger(__name__)
router = APIRouter()
MEDIA_DIR = Path("inbox-media")
SUMMARY = "id, source_url, status, title, created_at"
YOUTUBE_ID = r"[A-Za-z0-9_-]{11}"
BILI_ID = r"(?:BV[0-9A-Za-z]{10}|av[1-9][0-9]{0,17})"


def canonical_video(url: str) -> tuple[str, str]:
    """Parse allowlisted URL forms only. Never pass the original URL to a downloader."""
    try:
        parsed = urlsplit(url.strip())
        host = parsed.netloc.lower()
        path = parsed.path.rstrip("/")
        query = parse_qs(parsed.query, keep_blank_values=True, max_num_fields=64)
        if parsed.scheme not in {"https", "http"}:
            raise ValueError
        if host in downloader.YOUTUBE_HOSTS:
            video_id = ""
            if host == "youtu.be":
                video_id = path.removeprefix("/")
            elif path == "/watch" and len(query.get("v", [])) == 1:
                video_id = query["v"][0]
            elif match := re.fullmatch(
                r"/(?:shorts|live|embed)/(" + YOUTUBE_ID + ")", path
            ):
                video_id = match[1]
            if re.fullmatch(YOUTUBE_ID, video_id):
                return "yt-" + video_id, "https://www.youtube.com/watch?v=" + video_id
        if host in {"www.bilibili.com", "bilibili.com", "m.bilibili.com"}:
            if match := re.fullmatch(r"/video/(" + BILI_ID + ")", path):
                parts = query.get("p", ["1"])
                if len(parts) == 1 and re.fullmatch(r"[1-9][0-9]{0,4}", parts[0]):
                    video_id, part = match[1], parts[0]
                    return (
                        f"bili-{video_id}-p{part}",
                        f"https://www.bilibili.com/video/{video_id}/?p={part}",
                    )
    except ValueError:
        pass
    raise HTTPException(422, "请输入 YouTube 或哔哩哔哩的单个视频页面地址")


def enqueue(url: str) -> dict:
    key, source = canonical_video(url)
    with closing(database.inbox_connection()) as db, db:
        db.execute(
            """INSERT INTO inbox_item (id, source_url) VALUES (?, ?)
               ON CONFLICT(id) DO UPDATE SET status='queued' WHERE status='failed'""",
            (key, source),
        )
        return dict(
            db.execute(
                f"SELECT {SUMMARY} FROM inbox_item WHERE id=?", (key,)
            ).fetchone()
        )


def _claim() -> dict | None:
    with closing(database.inbox_connection()) as db, db:
        db.execute("BEGIN IMMEDIATE")
        item = db.execute(
            "SELECT id, source_url FROM inbox_item WHERE status='queued' ORDER BY rowid LIMIT 1"
        ).fetchone()
        if item:
            db.execute(
                "UPDATE inbox_item SET status='downloading' WHERE id=?", (item["id"],)
            )
        return dict(item) if item else None


async def process_next() -> bool:
    with downloader.inbox_download_slot() as available:
        if not available or not (item := _claim()):
            return False
        key = item["id"]
        try:
            MEDIA_DIR.mkdir(exist_ok=True)
            title, description = await downloader.download_inbox_audio(
                item["source_url"], key, MEDIA_DIR
            )
        except Exception:
            log.exception("收件箱视频下载失败：%s", key)
            with closing(database.inbox_connection()) as db, db:
                db.execute("UPDATE inbox_item SET status='failed' WHERE id=?", (key,))
        else:
            with closing(database.inbox_connection()) as db, db:
                db.execute(
                    """UPDATE inbox_item SET status='ready', title=?, description=?,
                       published_at=CURRENT_TIMESTAMP WHERE id=?""",
                    (title, description, key),
                )
        return True


async def run_worker() -> None:
    # A single application process owns downloads (same assumption as the playlist scheduler).
    with closing(database.inbox_connection()) as db, db:
        db.execute("UPDATE inbox_item SET status='queued' WHERE status='downloading'")
    while True:
        try:
            if await process_next():
                continue
        except Exception:
            log.exception("收件箱队列暂不可用")
        await asyncio.sleep(2)


@router.get("/api/admin/inbox")
def admin_status(_auth: None = Depends(require_admin)):
    with closing(database.inbox_connection()) as db:
        return {
            "items": [
                dict(row)
                for row in db.execute(
                    f"SELECT {SUMMARY} FROM inbox_item ORDER BY rowid DESC LIMIT 100"
                )
            ]
        }


@router.post("/api/admin/inbox", status_code=202)
async def admin_add(
    request: Request,
    url: str = Query(max_length=2048),
    _auth: None = Depends(require_admin),
):
    check_admin_request_origin(request)
    return enqueue(url)


@router.post("/api/inbox/add", status_code=202)
async def quick_add(request: Request, url: str = Query(max_length=2048)):
    expected = os.environ.get("ANYCAST_INBOX_TOKEN", "")
    auth = request.headers.get("authorization", "")
    if len(expected) < 32 or not secrets.compare_digest(
        auth.encode(), ("Bearer " + expected).encode()
    ):
        raise HTTPException(
            401, "请配置并使用收件箱专用令牌", headers={"WWW-Authenticate": "Bearer"}
        )
    if downloader.downloads_paused():
        raise HTTPException(503, "应用更新中，请稍后再试")
    return enqueue(url)


@router.get("/inbox/anycast.user.js", include_in_schema=False)
def userscript():
    return FileResponse(
        Path(__file__).with_name("anycast.user.js"), media_type="text/javascript"
    )


def _xml_text(value: str) -> str:
    return re.sub(
        r"[^\u0009\u000A\u000D\u0020-\uD7FF\uE000-\uFFFD\U00010000-\U0010FFFF]",
        "",
        value,
    )


@router.get("/inbox/feed.xml")
def inbox_feed(request: Request):
    feed = FeedGenerator()
    feed.load_extension("podcast")
    feed.id(str(request.url_for("inbox_feed")))
    feed.title("AnyCast 视频收件箱")
    feed.description("从 YouTube 和哔哩哔哩收藏的音频")
    feed.link(href=str(request.url_for("inbox_feed")), rel="self")
    feed.link(href=str(request.base_url))
    with closing(database.inbox_connection()) as db:
        for row in db.execute(
            "SELECT * FROM inbox_item WHERE status='ready' ORDER BY published_at, rowid"
        ):
            path = MEDIA_DIR / (row["id"] + ".m4a")
            try:
                size = path.stat().st_size
            except FileNotFoundError:
                continue
            entry = feed.add_entry()
            entry.guid(row["id"], permalink=False)
            entry.title(_xml_text(row["title"]) or row["id"])
            entry.description(_xml_text(row["description"]) or row["source_url"])
            entry.link(href=row["source_url"])
            entry.enclosure(
                str(request.url_for("inbox_audio", key=row["id"])),
                str(size),
                "audio/mp4",
            )
            entry.published(
                datetime.fromisoformat(row["published_at"]).replace(tzinfo=timezone.utc)
            )
    return Response(feed.rss_str(pretty=True), media_type="application/rss+xml")


@router.head("/inbox/media/{key}.m4a", include_in_schema=False, name="inbox_audio_head")
@router.get("/inbox/media/{key}.m4a")
def inbox_audio(key: str):
    with closing(database.inbox_connection()) as db:
        if not db.execute(
            "SELECT 1 FROM inbox_item WHERE id=? AND status='ready'", (key,)
        ).fetchone():
            raise HTTPException(404, "节目不存在")
    path = MEDIA_DIR / (key + ".m4a")
    if not path.is_file():
        raise HTTPException(404, "音频不存在")
    return FileResponse(path, media_type="audio/mp4")
