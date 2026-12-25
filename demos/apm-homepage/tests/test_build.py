import re
from pathlib import Path

import pytest

from apm_homepage.build import DEFAULT_CONTENT, PACKAGE_DIR, build, build_pages, load_content, main


@pytest.fixture
def site(tmp_path: Path) -> Path:
    build(DEFAULT_CONTENT, tmp_path / "dist")
    return tmp_path / "dist"


@pytest.fixture
def pages(tmp_path: Path) -> Path:
    build_pages(DEFAULT_CONTENT, tmp_path / "_site")
    return tmp_path / "_site"


def test_pages_layout_serves_the_site_from_home(pages: Path) -> None:
    assert (pages / "home" / "index.html").is_file()
    assert (pages / "home" / "zh-CN" / "index.html").is_file()
    assert (pages / "home" / "static" / "style.css").is_file()
    assert (pages / "home" / "static" / "img" / "hero-factory.jpg").is_file()
    assert not (pages / "static").exists()
    assert not (pages / "zh-CN").exists()


def test_pages_build_removes_a_stale_flat_build(tmp_path: Path) -> None:
    out = tmp_path / "_site"
    build(DEFAULT_CONTENT, out)
    build_pages(DEFAULT_CONTENT, out)
    assert not (out / "zh-CN").exists() and not (out / "static").exists()
    assert (out / "home" / "zh-CN" / "index.html").is_file()


def test_workflow_uploads_the_folder_that_pages_build_writes() -> None:
    repo_root = PACKAGE_DIR.parents[3]
    workflow = (repo_root / ".github" / "workflows" / "pages.yml").read_text(encoding="utf-8")
    built = re.findall(r"apm-homepage --pages (\S+)", workflow)
    uploaded = re.findall(r"upload-pages-artifact@\S+\s+with:\s+path: (\S+)", workflow)
    assert built and built == uploaded


def test_pages_root_redirects_to_relative_home(pages: Path) -> None:
    html = (pages / "index.html").read_text(encoding="utf-8")
    targets = set(re.findall(r'(?:href|url=)=?"?([^"\s>]*home/[^"\s>]*)', html))
    assert targets == {"home/"}
    assert 'http-equiv="refresh"' in html and 'content="0; url=home/"' in html
    assert 'rel="canonical" href="home/"' in html
    assert 'location.replace("home/")' in html


def test_pages_layout_has_no_root_relative_paths(pages: Path) -> None:
    for page in sorted(pages.rglob("*.html")):
        html = page.read_text(encoding="utf-8")
        for ref in re.findall(r'(?:src|href)="(/(?!/)[^"]*)"', html):
            raise AssertionError(f"{page}: root-relative path {ref}")


def test_pages_layout_links_assets_that_exist(pages: Path) -> None:
    for page in (pages / "home" / "index.html", pages / "home" / "zh-CN" / "index.html"):
        html = page.read_text(encoding="utf-8")
        for ref in re.findall(r'(?:src|href)="((?:\.\./)*static/[^"]+)"', html):
            assert (page.parent / ref).resolve().is_file(), f"{page}: missing {ref}"


def test_main_writes_default_layout_without_pages_option(tmp_path: Path) -> None:
    assert main(["--out", str(tmp_path / "dist")]) == 0
    assert (tmp_path / "dist" / "index.html").is_file()
    assert not (tmp_path / "dist" / "home").exists()


def test_main_pages_option_writes_pages_layout(tmp_path: Path) -> None:
    assert main(["--pages", str(tmp_path / "_site")]) == 0
    assert (tmp_path / "_site" / "home" / "index.html").is_file()
    assert (tmp_path / "_site" / "index.html").is_file()


def test_builds_one_page_per_locale(site: Path) -> None:
    assert (site / "index.html").is_file()
    assert (site / "zh-CN" / "index.html").is_file()


def test_pages_link_assets_that_exist(site: Path) -> None:
    for page in (site / "index.html", site / "zh-CN" / "index.html"):
        html = page.read_text(encoding="utf-8")
        for ref in re.findall(r'(?:src|href)="((?:\.\./)*static/[^"]+)"', html):
            assert (page.parent / ref).resolve().is_file(), f"{page}: missing {ref}"


def test_pages_use_no_root_relative_paths(site: Path) -> None:
    # GitHub Pages serves the site under /apm-community/home/, so "/x" would break.
    pages = sorted(site.rglob("*.html"))
    assert pages
    for page in pages:
        html = page.read_text(encoding="utf-8")
        for ref in re.findall(r'(?:src|href)="(/(?!/)[^"]*)"', html):
            raise AssertionError(f"{page}: root-relative path {ref}")


def test_language_switch_and_lang_attribute(site: Path) -> None:
    en = (site / "index.html").read_text(encoding="utf-8")
    zh = (site / "zh-CN" / "index.html").read_text(encoding="utf-8")
    assert '<html lang="en">' in en and 'href="zh-CN/index.html"' in en
    assert '<html lang="zh-CN">' in zh and 'href="../index.html"' in zh


def test_every_locale_has_the_same_keys() -> None:
    locales = load_content(DEFAULT_CONTENT)["locales"]
    keys = [set(loc) for loc in locales.values()]
    assert all(k == keys[0] for k in keys)


def test_unknown_default_locale_is_rejected(tmp_path: Path) -> None:
    bad = tmp_path / "site.toml"
    bad.write_text('[site]\ndefault_locale = "fr"\n[locales.en]\nlabel = "English"\n')
    with pytest.raises(ValueError):
        load_content(bad)


def test_every_locale_has_the_same_slides() -> None:
    locales = load_content(DEFAULT_CONTENT)["locales"]
    kinds = [[s["kind"] for s in loc["slides"]] for loc in locales.values()]
    assert all(k == kinds[0] for k in kinds)
    assert kinds[0][0] == "hero" and kinds[0][-1] == "cta"
    for loc in locales.values():
        for slide in loc["slides"]:
            assert slide["label"] and slide["line"] and slide["foot"]
            assert slide["big"] or slide["kind"] in ("image", "features")


def test_hero_lists_providers_and_pages_show_contact(site: Path) -> None:
    content = load_content(DEFAULT_CONTENT)
    for page in (site / "index.html", site / "zh-CN" / "index.html"):
        html = page.read_text(encoding="utf-8")
        for provider in content["site"]["providers"]:
            assert provider["name"] in html
        assert f'href="mailto:{content["site"]["contact_email"]}"' in html


def test_features_slide_follows_the_hero() -> None:
    for loc in load_content(DEFAULT_CONTENT)["locales"].values():
        slides = loc["slides"]
        assert slides[1]["kind"] == "features"
        for item in slides[1]["items"]:
            assert item["title"] and item["body"]
            assert (PACKAGE_DIR / "static" / "img" / "icons" / f"{item['icon']}.svg").is_file()
