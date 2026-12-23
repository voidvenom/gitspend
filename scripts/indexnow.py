# Python 3, indexnow.py, repository root. Submit only public canonical pages.
import argparse
import json
import os
import re
import subprocess
import time
import xml.etree.ElementTree as ET
from pathlib import Path

HOST = 'gitspend.dev'
ORIGIN = 'https://' + HOST
SITEMAP = Path('web-landing/sitemap.xml')


def pages(xml):
    urls = set()
    for node in ET.fromstring(xml).iterfind('./{*}url/{*}loc'):
        url = node.text or ''
        if not url.startswith(ORIGIN + '/') or not re.fullmatch(r'/(?:[a-z0-9-]+/)*', url[len(ORIGIN):]):
            raise ValueError('Unexpected URL in sitemap')
        urls.add(url)
    if not 0 < len(urls) <= 10000:
        raise ValueError('Invalid sitemap size')
    return urls


def changes(base):
    current = pages(SITEMAP.read_bytes())
    if not base:
        return current
    if not re.fullmatch('[a-f0-9]{40}', base):
        raise ValueError('Expected a complete base commit SHA')
    previous = pages(subprocess.check_output(['git', 'show', f'{base}:{SITEMAP}']))
    paths = subprocess.check_output(['git', 'diff', '--name-only', '--no-renames', '-z',
                                     base, 'HEAD', '--', 'web-landing/']).split(b'\0')
    changed = set(paths)
    updated = {url for url in current & previous
               if f'web-landing{url[len(ORIGIN):]}index.html'.encode() in changed}
    return updated | (current ^ previous)


def submit(urls):
    if len(urls) > 10000:
        raise ValueError('Too many changes for a single submission')
    key = os.environ.pop('INDEXNOW_KEY').strip()
    if not re.fullmatch('[a-f0-9]{32}', key):
        raise ValueError('Expected a 32-character IndexNow proof')
    # Keep the challenge out of command arguments and diagnostic output.
    # The build check can finish before the new version reaches this edge.
    for delay in (0, 5, 15, 30):
        time.sleep(delay)
        result = subprocess.run(['curl', '--silent', '--max-time', '10', '--config', '-',
                                 '--write-out', '%{response_code}'],
                                input=f'url = "{ORIGIN}/{key}.txt"\n', capture_output=True, text=True)
        if result.returncode:
            raise RuntimeError(f'Ownership check failed: curl exit {result.returncode}')
        status = result.stdout[-3:]
        if status != '404':
            break
    if status != '200' or result.stdout[:-3] != key:
        raise RuntimeError(f'Production ownership proof mismatch (HTTP {status})')
    payload = json.dumps({'host': HOST, 'key': key, 'urlList': sorted(urls)})
    response = subprocess.run(['curl', '--silent', '--max-time', '30', '--output', '/dev/null',
                               '--write-out', '%{response_code}', '--header', 'Content-Type: application/json; charset=utf-8',
                               '--data-binary', '@-', 'https://api.indexnow.org/indexnow'],
                              input=payload, text=True, capture_output=True, check=True)
    if response.stdout not in ('200', '202'):
        raise RuntimeError(f'IndexNow returned HTTP {response.stdout}')
    print(f'IndexNow HTTP {response.stdout}: {len(urls)} URLs submitted')


if __name__ == '__main__':
    parser = argparse.ArgumentParser()
    parser.add_argument('--base', help='Previous deployed commit; omit for initial submission')
    parser.add_argument('--submit', action='store_true', help='Send instead of previewing the URL list')
    args = parser.parse_args()
    urls = changes(args.base)
    if args.submit and urls:
        submit(urls)
    else:
        print(json.dumps(sorted(urls), indent=2))
