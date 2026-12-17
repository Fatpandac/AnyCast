# -*- coding: utf-8 -*-
from xml.etree import ElementTree as ET

import pytest
from fastapi.testclient import TestClient

from src import database, main


@pytest.fixture
def client(monkeypatch, tmp_path):
    from src import config, downloader
    from threading import Event

    monkeypatch.setattr(downloader, "_cancel_downloads", Event())
    monkeypatch.setattr(downloader, "_updates_paused", False)
    cfg = tmp_path / "config.yaml"
    cfg.write_text("podcasts: []\n")
    monkeypatch.setattr(config, "__get_config_file", lambda: str(cfg))
    monkeypatch.setenv("ANYCAST_ADMIN_PASSWORD", "test-only")
    monkeypatch.chdir(tmp_path)
    monkeypatch.setattr(database, "get_config", lambda: {"podcasts": []})
    monkeypatch.setenv("ANYCAST_INBOX_TOKEN", "s" * 40)
    database.init_database()
    return TestClient(main.app)


YOUTUBE = "https://www.youtube.com/watch?v=abcdefghij1&list=ignored"
BILI = "https://www.bilibili.com/video/BV1xx411c7mD/?p=2&share_source=ignored"
AUTH = {"Authorization": "Bearer " + "s" * 40}
API = "/api/inbox/add"


def test_public_feed_is_stable_and_initially_empty(client):
    response = client.get("/inbox/feed.xml")
    assert response.status_code == 200
    assert ET.fromstring(response.content).findall("./channel/item") == []


def test_safe_authenticated_submission_and_dedup(client):
    query = {"url": YOUTUBE}
    assert client.get(API, params=query).status_code == 405
    assert client.post(API, params=query).status_code == 401
    first = client.post(API, params=query, headers=AUTH)
    assert first.status_code == 202
    short = client.post(
        API, params={"url": "https://youtu.be/abcdefghij1?t=3"}, headers=AUTH
    )
    assert short.json()["id"] == first.json()["id"]
    assert short.json()["status"] == "queued"
    assert first.json()["source_url"] == "https://www.youtube.com/watch?v=abcdefghij1"
    assert client.get("/api/admin/inbox", headers=AUTH).status_code == 401


@pytest.mark.parametrize(
    "url",
    [
        "https://example.com/video",
        "file:///etc/hosts",
        "https://youtube.com.evil.test/watch?v=abcdefghij1",
        "https://www.youtube.com:999/watch?v=abcdefghij1",
        "https://user@youtube.com/watch?v=abcdefghij1",
        "https://www.youtube.com/playlist?list=abc",
        "https://www.bilibili.com/video/no-id/",
    ],
)
def test_only_individual_platform_videos_are_allowed(client, url):
    assert client.post(API, params={"url": url}, headers=AUTH).status_code == 422


def test_download_worker_publishes_once_and_serves_real_enclosure(client, monkeypatch):
    import asyncio
    from src import inbox, downloader

    seen = []

    async def fake(source, key, folder):
        seen.append(source)
        (folder / (key + ".m4a")).write_bytes(b"fixture-audio")
        return "Title <&>", "Details"

    monkeypatch.setattr(downloader, "download_inbox_audio", fake)
    response = client.post(API, params={"url": BILI}, headers=AUTH)
    assert response.status_code == 202
    assert (
        response.json()["source_url"]
        == "https://www.bilibili.com/video/BV1xx411c7mD/?p=2"
    )
    assert not ET.fromstring(client.get("/inbox/feed.xml").content).findall(
        "./channel/item"
    )
    assert asyncio.run(inbox.process_next())
    assert not asyncio.run(inbox.process_next())
    entry = ET.fromstring(client.get("/inbox/feed.xml").content).find("./channel/item")
    assert entry is not None
    assert entry.findtext("title") == "Title <&>"
    enclosure = entry.find("enclosure")
    assert enclosure is not None
    assert enclosure.attrib["length"] == str(len(b"fixture-audio"))
    assert enclosure.attrib["type"] == "audio/mp4"
    assert client.get(enclosure.attrib["url"]).content == b"fixture-audio"
    assert (
        client.post(API, params={"url": BILI}, headers=AUTH).json()["status"] == "ready"
    )
    assert len(seen) == 1


def test_bili_uses_existing_bilix_and_ffmpeg_not_ytdlp(client, monkeypatch, tmp_path):
    import asyncio
    import shutil
    import wave
    from types import SimpleNamespace
    from src import downloader, inbox

    if not shutil.which("ffmpeg"):
        pytest.skip("ffmpeg not installed")

    class LocalBili:
        client = object()

        def __init__(self, **kwargs):
            pass

        async def __aenter__(self):
            return self

        async def __aexit__(self, *args):
            pass

        async def get_video(self, url, path, only_audio, video_info):
            assert only_audio and url.endswith("?p=2")
            with wave.open(str(path / "part.wav"), "wb") as out:
                out.setparams((1, 2, 8000, 8000, "NONE", ""))
                out.writeframes(b"\x00\x00" * 8000)

    async def get_info(client, url):
        return SimpleNamespace(
            title="Local clip",
            desc="Fixture",
            p=1,
            pages=[None, SimpleNamespace(p_name="Part 2")],
        )

    monkeypatch.setattr(downloader, "DownloaderBilibili", LocalBili)
    monkeypatch.setattr(downloader.api, "get_video_info", get_info)

    def not_youtube(*args):
        raise AssertionError("Bilibili must not require yt-dlp or YouTube cookies")

    monkeypatch.setattr(downloader, "_extract_youtube_info", not_youtube)
    key = client.post(API, params={"url": BILI}, headers=AUTH).json()["id"]
    assert asyncio.run(inbox.process_next())
    media = client.get(f"/inbox/media/{key}.m4a")
    assert media.status_code == 200
    assert media.content[4:8] == b"ftyp"
    assert b"Part 2" in client.get("/inbox/feed.xml").content


def test_failed_item_stays_out_of_feed_and_can_retry(client, monkeypatch):
    import asyncio
    from src import downloader, inbox

    async def fail(*args):
        raise RuntimeError("fixture download failure")

    monkeypatch.setattr(downloader, "download_inbox_audio", fail)
    key = client.post(API, params={"url": YOUTUBE}, headers=AUTH).json()["id"]
    assert asyncio.run(inbox.process_next())
    assert client.get(f"/inbox/media/{key}.m4a").status_code == 404
    assert (
        client.post(API, params={"url": YOUTUBE}, headers=AUTH).json()["status"]
        == "queued"
    )


def test_admin_auth_origin_and_userscript_distribution(client):
    url = {"url": YOUTUBE}
    assert client.post("/api/admin/inbox", params=url).status_code == 401
    admin = ("admin", "test-only")
    assert (
        client.post(
            "/api/admin/inbox",
            params=url,
            auth=admin,
            headers={"Origin": "https://other.test"},
        ).status_code
        == 403
    )
    assert client.post("/api/admin/inbox", params=url, auth=admin).status_code == 202
    assert (
        client.get("/api/admin/inbox", auth=admin).json()["items"][0]["status"]
        == "queued"
    )
    script = client.get("/inbox/anycast.user.js")
    assert script.status_code == 200 and "// ==UserScript==" in script.text
