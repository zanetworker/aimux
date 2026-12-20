"""Tests for check_docs.py: run with `python3 -m pytest docs-site/scripts -q`."""
import os
import sys

sys.path.insert(0, os.path.dirname(__file__))
import check_docs  # noqa: E402


def write(path, text):
    os.makedirs(os.path.dirname(path), exist_ok=True)
    with open(path, "w", encoding="utf-8") as f:
        f.write(text)


def test_links_ok_when_page_and_anchor_exist(tmp_path):
    write(tmp_path / "dist/index.html", '<a href="/guides/a/#start">x</a>')
    write(tmp_path / "dist/guides/a/index.html", '<h2 id="start">Start</h2>')
    assert check_docs.broken_links(str(tmp_path / "dist")) == []


def test_links_report_missing_page_and_missing_anchor(tmp_path):
    write(tmp_path / "dist/index.html", '<a href="/guides/gone/">x</a><a href="/guides/a/#nope">y</a>')
    write(tmp_path / "dist/guides/a/index.html", '<h2 id="start">Start</h2>')
    got = {(href, why) for _, href, why in check_docs.broken_links(str(tmp_path / "dist"))}
    assert got == {("/guides/gone/", "missing page"), ("/guides/a/#nope", "missing anchor")}


def test_links_ignore_external_and_check_files(tmp_path):
    write(tmp_path / "dist/index.html", '<a href="https://example.com/x">e</a><a href="/demo.gif">g</a>')
    assert check_docs.broken_links(str(tmp_path / "dist")) == [("/", "/demo.gif", "missing file")]


def test_style_flags_em_dash_rule_and_blockquote_in_guides(tmp_path):
    write(tmp_path / "docs/guides/bad.mdx", "---\ntitle: Bad\n---\n\nIt is fast \u2014 really.\n\n---\n\n> quoted\n")
    problems = check_docs.style_problems(str(tmp_path / "docs"))
    kinds = sorted(k for _, _, k in problems)
    assert kinds == ["blockquote", "em dash", "horizontal rule"]


def test_style_skips_frontmatter_code_and_reference_pages(tmp_path):
    write(tmp_path / "docs/guides/ok.mdx", "---\ntitle: Ok\n---\n\n```text\nA \u2014 B\n> not a quote\n```\n")
    write(tmp_path / "docs/reference/old.mdx", "---\ntitle: Old\n---\n\nKept verbatim \u2014 fine.\n")
    assert check_docs.style_problems(str(tmp_path / "docs")) == []


def test_style_skips_unpublished_draft_guides(tmp_path):
    write(tmp_path / "docs/guides/hidden.mdx", "---\ntitle: Hidden\ndraft: true\n---\n\nStill old \u2014 not published.\n")
    assert check_docs.style_problems(str(tmp_path / "docs")) == []
