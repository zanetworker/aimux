#!/usr/bin/env python3
"""Checks the docs site stays whole and in its style (docs-site/STYLE.md).

    python3 scripts/check_docs.py dist src/content/docs

Fails (exit 1) on:
  - an internal link in the built site whose page, file or anchor does not exist;
  - an em dash, a `---` rule or a `>` blockquote in the prose of a guide or of the
    getting-started page (reference pages keep their older text as it was moved).
Standard library only.
"""
import html
import os
import re
import sys
from urllib.parse import unquote, urljoin, urlparse


def _pages(dist):
    pages = {}
    for d, _, files in os.walk(dist):
        for f in files:
            if f.endswith(".html"):
                path = os.path.join(d, f)
                rel = "/" + os.path.relpath(path, dist).replace(os.sep, "/")
                if rel.endswith("index.html"):
                    rel = rel[: -len("index.html")]
                with open(path, encoding="utf-8") as fh:
                    pages[rel] = fh.read()
    return pages


def broken_links(dist):
    """Every internal link in the built site that points nowhere, as (page, href, why)."""
    pages = _pages(dist)
    ids = {k: set(re.findall(r'\sid="([^"]+)"', v)) for k, v in pages.items()}
    bad = set()
    for page, text in pages.items():
        for href in re.findall(r'<a [^>]*href="([^"]+)"', text):
            href = html.unescape(href)
            if href.startswith(("http:", "https:", "mailto:")):
                continue
            url = urlparse(urljoin(page, href))
            path = unquote(url.path)
            if "." in path.rsplit("/", 1)[-1]:
                if not os.path.exists(os.path.join(dist, path.lstrip("/"))):
                    bad.add((page, href, "missing file"))
                continue
            if not path.endswith("/"):
                path += "/"
            if path not in pages:
                bad.add((page, href, "missing page"))
            elif url.fragment and url.fragment not in ids[path]:
                bad.add((page, href, "missing anchor"))
    return sorted(bad)


def _prose_lines(text):
    """(line number, line) for each line outside the frontmatter and code fences."""
    lines = text.split("\n")
    start = 0
    if lines and lines[0].strip() == "---":
        for i in range(1, len(lines)):
            if lines[i].strip() == "---":
                start = i + 1
                break
    fenced = False
    for n, line in enumerate(lines[start:], start=start + 1):
        if line.lstrip().startswith("```"):
            fenced = not fenced
            continue
        if not fenced:
            yield n, line


def style_problems(docs):
    """Style breaks in the guides and the getting-started page, as (file, line, kind)."""
    targets = [os.path.join(docs, "getting-started.mdx")]
    guides = os.path.join(docs, "guides")
    if os.path.isdir(guides):
        targets += [os.path.join(guides, f) for f in sorted(os.listdir(guides)) if f.endswith(".mdx")]
    problems = []
    for path in targets:
        if not os.path.exists(path):
            continue
        with open(path, encoding="utf-8") as fh:
            text = fh.read()
        if re.search(r"^draft:\s*true\s*$", text, re.M):
            continue  # not published
        for n, line in _prose_lines(text):
            if "\u2014" in line:
                problems.append((path, n, "em dash"))
            if line.strip() == "---":
                problems.append((path, n, "horizontal rule"))
            if re.match(r"\s*> ", line):
                problems.append((path, n, "blockquote"))
    return problems


def main(argv):
    if len(argv) != 3:
        print(__doc__.strip(), file=sys.stderr)
        return 2
    dist, docs = argv[1], argv[2]
    if not os.path.isdir(dist):
        print(f"check_docs: {dist} is not a directory; run the docs build first", file=sys.stderr)
        return 2
    links = broken_links(dist)
    style = style_problems(docs)
    for page, href, why in links:
        print(f"{why}: {href} (linked from {page})")
    for path, n, kind in style:
        print(f"{kind}: {path}:{n} (see docs-site/STYLE.md)")
    if links or style:
        print(f"{len(links)} broken links, {len(style)} style problems", file=sys.stderr)
        return 1
    print("docs ok: no broken links, guides in style")
    return 0


if __name__ == "__main__":
    sys.exit(main(sys.argv))
