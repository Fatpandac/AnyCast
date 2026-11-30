# -*- coding: utf-8 -*-
import base64
import shutil
from pathlib import Path
from xml.etree import ElementTree

import httpx
import pytest
from fastapi.testclient import TestClient

from src import config, database, main

VIDEO_ID = "uiHNS4ErZgQ"
WEBP = f"https://i.ytimg.com/vi_webp/{VIDEO_ID}/maxresdefault.webp"
JPG = f"https://i.ytimg.com/vi/{VIDEO_ID}/hqdefault.jpg"
PNG = "https://example.com/cover.png"
ITUNES_IMAGE = "{http://www.itunes.com/dtds/podcast-1.0.dtd}image"
WEBP_BYTES = base64.b64decode(
    "UklGRjwAAABXRUJQVlA4IDAAAADQAQCdASoQABAAAgA0JaACdLoB+AADsAD+8Oj3/yC5YXXI1/8gP+QH/ID/+PIAAAA="
)


@pytest.fixture
def client(monkeypatch, tmp_path):
    config_path = tmp_path / "config.yaml"
    config_path.write_text(
        "podcasts:\n"
        "  - name: weekly\n"
        "    url: https://www.youtube.com/playlist?list=PL123\n"
        "    update_period_cron: '0 * * * *'\n",
        encoding="utf-8",
    )
    monkeypatch.setattr(config, "__get_config_file", lambda: str(config_path))
    monkeypatch.chdir(tmp_path)
    database.init_database()
    return TestClient(main.app, raise_server_exceptions=False)


def save_episode(episode_id, cover):
    database.save_episode(
        "weekly",
        episode_id,
        "Episode",
        f"https://youtu.be/{episode_id}",
        f"{episode_id}.m4a",
        cover_image_url=cover,
    )


def get_feed(client):
    response = client.get("/rss/weekly")
    assert response.status_code == 200
    channel = ElementTree.fromstring(response.content).find("channel")
    assert channel is not None
    return channel


def xml_attribute(node: ElementTree.Element, tag: str, attribute: str) -> str:
    child = node.find(tag)
    assert child is not None
    return child.attrib[attribute]


def test_rss_links_to_local_jpeg_for_youtube_webp(client):
    database.update_podcast_metadata("weekly", None, None, WEBP)
    save_episode(VIDEO_ID, WEBP)
    save_episode("two", PNG)
    save_episode("three", JPG)

    channel = get_feed(client)
    channel_image = xml_attribute(channel, ITUNES_IMAGE, "href")
    assert channel_image.startswith("http://testserver/artwork/")
    assert channel_image.endswith(".jpg")
    assert channel.findtext("image/url") == channel_image

    items = {item.findtext("guid"): item for item in channel.findall("item")}
    assert set(items) == {VIDEO_ID, "two", "three"}
    assert (
        xml_attribute(items[VIDEO_ID], "enclosure", "url")
        == f"http://testserver/media/weekly/{VIDEO_ID}.m4a"
    )
    episode_image = xml_attribute(items[VIDEO_ID], ITUNES_IMAGE, "href")
    assert episode_image.startswith("http://testserver/artwork/")
    assert episode_image.endswith(".jpg")
    assert xml_attribute(items["two"], ITUNES_IMAGE, "href") == PNG
    assert xml_attribute(items["three"], ITUNES_IMAGE, "href") == JPG


def test_artwork_rejects_sources_outside_youtube_cdn(client):
    save_episode(VIDEO_ID, WEBP.replace("i.ytimg.com", "i.ytimg.com.example.com"))
    channel = get_feed(client)
    assert channel.find(f"item/{ITUNES_IMAGE}") is None
    assert client.get(f"/artwork/weekly/{VIDEO_ID}/{'0' * 64}.jpg").status_code == 404


@pytest.mark.skipif(not shutil.which("ffmpeg"), reason="requires ffmpeg")
def test_youtube_artwork_is_converted_once_and_saved_as_jpeg(client, monkeypatch):
    database.update_podcast_metadata("weekly", None, None, WEBP)
    save_episode(VIDEO_ID, WEBP)
    channel = get_feed(client)
    episode_url = xml_attribute(channel, f"item/{ITUNES_IMAGE}", "href")
    channel_url = xml_attribute(channel, ITUNES_IMAGE, "href")
    upstream_requests = []

    def fetch(request):
        upstream_requests.append(str(request.url))
        return httpx.Response(200, stream=httpx.ByteStream(WEBP_BYTES))

    with httpx.Client(transport=httpx.MockTransport(fetch)) as upstream:
        monkeypatch.setattr(httpx, "stream", upstream.stream)
        episode_cover = client.get(episode_url)
        channel_cover = client.get(channel_url)
        head = client.head(episode_url)

    assert episode_cover.status_code == channel_cover.status_code == 200
    assert head.status_code == 200
    assert head.headers["content-length"] == str(len(episode_cover.content))
    assert head.content == b""
    assert episode_cover.headers["content-type"] == "image/jpeg"
    assert episode_cover.content.startswith(b"\xff\xd8")
    assert channel_cover.content == episode_cover.content
    assert upstream_requests == [WEBP]
    (cached,) = Path("downloads/.artwork").glob("*.jpg")
    assert cached.read_bytes() == episode_cover.content
    episode = database.get_podcast_by_episode("weekly", VIDEO_ID)
    assert episode is not None
    assert episode["cover_image_url"] == WEBP


def test_artwork_refuses_redirects(client, monkeypatch):
    save_episode(VIDEO_ID, WEBP)
    channel = get_feed(client)
    cover_url = xml_attribute(channel, f"item/{ITUNES_IMAGE}", "href")
    assert xml_attribute(channel, ITUNES_IMAGE, "href") == cover_url
    requested = []

    def redirect(request):
        requested.append(str(request.url))
        return httpx.Response(302, headers={"Location": "http://127.0.0.1/private"})

    with httpx.Client(transport=httpx.MockTransport(redirect)) as upstream:
        monkeypatch.setattr(httpx, "stream", upstream.stream)
        assert client.get(cover_url).status_code == 502

    assert requested == [WEBP]
    assert not list(Path("downloads/.artwork").glob("*.jpg"))
