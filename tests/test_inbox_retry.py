# -*- coding: utf-8 -*-
import asyncio
import sqlite3
from contextlib import closing

from src import database, downloader, inbox, ytdlp
from test_inbox import API, AUTH, YOUTUBE
from test_inbox import client as inbox_client

client = inbox_client
ADMIN = ("admin", "test-only")


def test_retry_is_scoped_to_the_failed_attempt_and_cannot_requeue_while_active(
    client, monkeypatch
):
    async def fails(*args):
        raise ytdlp.DownloadCommandError(
            "HTTP Error 403: Forbidden; fixture-private-text", cookies_expired=True
        )

    monkeypatch.setattr(downloader, "download_inbox_audio", fails)
    key = client.post(API, params={"url": YOUTUBE}, headers=AUTH).json()["id"]
    url = f"/api/admin/inbox/{key}/retry"

    def retry(attempt):
        response = client.post(url, auth=ADMIN, params={"attempt": attempt})
        assert response.status_code == 202
        return response.json()

    assert client.post(url, params={"attempt": 0}).status_code == 401
    assert retry(0)["status"] == "queued"
    assert asyncio.run(inbox.process_next())
    failure = client.get("/api/admin/inbox", auth=ADMIN).json()["items"][0]
    assert failure["attempt"] == 1
    assert failure["failure_code"] == "youtube_cookie_expired"
    assert "fixture-private-text" not in str(failure)

    assert retry(1)["status"] == "queued"
    assert retry(1)["status"] == "queued"
    assert retry(1)["failure_code"] == ""

    async def queued_attempt_with_old_request(*args):
        assert retry(1)["status"] == "downloading"
        assert retry(2)["status"] == "downloading"
        dup = client.post(API, params={"url": YOUTUBE}, headers=AUTH).json()
        assert dup["status"] == "downloading"
        raise ytdlp.DownloadCommandError("HTTP Error 403: Forbidden")

    monkeypatch.setattr(
        downloader, "download_inbox_audio", queued_attempt_with_old_request
    )
    assert asyncio.run(inbox.process_next())
    stale = retry(1)
    assert stale["status"] == "failed"
    assert stale["attempt"] == 2
    assert stale["failure_code"] == "youtube_forbidden"
    assert not asyncio.run(inbox.process_next())
    assert retry(2)["status"] == "queued"


def test_schema_migrates_old_inbox_items_without_passive_retries(client):
    with closing(sqlite3.connect("database.db")) as db, db:
        db.execute("DROP TABLE inbox_item")
        db.execute(
            """CREATE TABLE inbox_item (
                id text PRIMARY KEY, source_url text, status text, title text,
                description text, created_at text, published_at text
            )"""
        )
        db.execute(
            "INSERT INTO inbox_item VALUES ('yt-legacy', ?, 'failed', '', '', 'date', NULL)",
            (YOUTUBE,),
        )
    database.init_database()
    database.init_database()
    before = client.get("/api/admin/inbox", auth=ADMIN).json()["items"][0]
    assert before["status"] == "failed"
    assert before["attempt"] == 0
    assert before["failure_code"] == ""
    response = client.post(
        "/api/admin/inbox/yt-legacy/retry", auth=ADMIN, params={"attempt": 0}
    )
    assert response.json()["status"] == "queued"
