#!/usr/bin/env python3
"""Validate generated local HTML links and fragments without external requests."""
import argparse
from html.parser import HTMLParser
from pathlib import Path
from urllib.parse import unquote, urljoin, urlsplit


class Page(HTMLParser):
    def __init__(self, source):
        super().__init__()
        self.ids = set()
        self.links = []
        self.feed(source)

    def handle_starttag(self, tag, attrs):
        attrs = dict(attrs)
        if attrs.get("id"):
            self.ids.add(attrs["id"])
        if tag == "a" and attrs.get("name"):
            self.ids.add(attrs["name"])
        for key in ("href", "src"):
            if attrs.get(key):
                self.links.append(attrs[key])


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--root", required=True, type=Path)
    parser.add_argument("--base-url", required=True)
    args = parser.parse_args()
    root = args.root.resolve()
    base = urlsplit(args.base_url)
    pages = {f: Page(f.read_text()) for f in root.rglob("*.html")}
    errors = []
    checked = 0
    for source, page in pages.items():
        relative = source.relative_to(root).as_posix()
        current_url = urljoin(args.base_url, relative.removesuffix("index.html"))
        for link in page.links:
            url = urlsplit(urljoin(current_url, link))
            if url.scheme not in ("http", "https") or url.netloc != base.netloc:
                continue
            path = unquote(url.path)
            if not path.startswith(base.path):
                errors.append(f"{relative}: outside base path: {link}")
                continue
            target = (root / path[len(base.path):]).resolve()
            if not target.is_relative_to(root):
                errors.append(f"{relative}: outside output directory: {link}")
                continue
            if target.is_dir():
                target = target / "index.html"
            if not target.is_file():
                errors.append(f"{relative}: missing target: {link}")
            elif url.fragment and target in pages and unquote(url.fragment) not in pages[target].ids:
                errors.append(f"{relative}: missing fragment: {link}")
            checked += 1
    if errors:
        raise SystemExit("\n".join(errors))
    print(f"Validated {len(pages)} HTML pages and {checked} internal links at {args.base_url}")


if __name__ == "__main__":
    main()
