"""Run `make site` from the repo root. Only the templates and dictionaries are sources."""
import hashlib
import json
import re
from functools import cache
from html import escape, unescape
from html.parser import HTMLParser
from pathlib import Path
from urllib.parse import urljoin

from guides import guide_pages

SITE = Path('web-landing')
SOURCE = Path('scripts')
ORIGIN = 'https://gitspend.dev'
LANGS = {'en': 'en_US', 'zh': 'zh_CN', 'tr': 'tr_TR', 'de': 'de_DE', 'fr': 'fr_FR'}
DEMO = {
    'en': 'Explore 30 days of sample AI coding costs. Filter by repository, compare branches and try a budget without installing the CLI or uploading logs.',
    'tr': '30 günlük örnek yapay zekâ harcamalarını incele. Kurulum yapmadan veya günlük yüklemeden depoları filtrele, dalları karşılaştır ve bütçeni dene.',
    'de': 'Erkunde die KI-Kosten von 30 Beispieltagen. Filtere nach Repository, vergleiche Branches und teste ein Budget ohne Installation oder Log-Upload.',
    'fr': 'Explorez 30 jours de dépenses IA simulées. Filtrez par dépôt, comparez les branches et testez un budget sans installation ni envoi de journaux.',
    'zh': '查看 30 天的 AI 编程费用示例，按仓库筛选、对比分支并测试预算，无需安装 CLI 或上传日志。',
}
VOID = set('area base br col embed hr img input link meta param source track wbr'.split())


@cache
def asset_url(path):
    digest = hashlib.sha256((SITE / path.lstrip('/')).read_bytes()).hexdigest()
    return f'{path}?v={digest[:12]}'


def dictionary(path):
    source = path.read_text()
    return json.JSONDecoder().raw_decode(source.split('window.GITSPEND_I18N = ', 1)[1])[0]


def route(lang, path):
    return path if lang == 'en' else '/' + lang + path


def attr(raw, name, value):
    token = f'{name}="{escape(value)}"'
    pattern = rf'''(?<=\s){re.escape(name)}=(?:"[^"]*"|'[^']*')'''
    if re.search(pattern, raw):
        return re.sub(pattern, lambda _: token, raw, count=1)
    return re.sub(r'\s*/?>$', lambda m: ' ' + token + m[0], raw)


class Page(HTMLParser):
    """Keep original SVG, inline scripts and CSS intact. Translate markup slots bottom-up."""
    def __init__(self, path, lang, labels, guide):
        super().__init__()
        self.path, self.lang, self.labels, self.guide = path, lang, labels, guide
        self.url = ORIGIN + route(lang, path)
        self.stack = []
        self.out = []
        self.slots = {}
        self.faq = {}
        self.schema = None

    def translate(self, text):
        return self.guide[text] if self.guide else text

    def handle_decl(self, decl):
        self.out.append(f'<!{decl}>')

    def handle_comment(self, text):
        self.out.append(f'<!--{text}-->')

    def handle_data(self, text):
        if self.stack and self.stack[-1][0] in ('script', 'style'):
            self.out.append(text)
            return
        if self.guide is not None and text.strip() and not any(
                t[0] in ('code', 'pre') or 'data-i18n' in t[1] for t in self.stack):
            text = text.replace(text.strip(), self.translate(text.strip()))
        self.out.append(escape(text, quote=False))

    def handle_startendtag(self, tag, attrs):
        self.start(tag, dict(attrs), True)

    def handle_starttag(self, tag, attrs):
        self.start(tag, dict(attrs), tag in VOID)

    def start(self, tag, attrs, single):
        raw = self.get_starttag_text()
        if tag == 'html':
            raw = attr(raw, 'lang', self.lang)
        if tag == 'link' and attrs.get('rel') == 'canonical':
            raw = attr(raw, 'href', self.url)
        if tag == 'meta':
            key = attrs.get('property', attrs.get('name'))
            if key == 'description':
                self.description = (DEMO[self.lang] if self.path == '/demo/' else
                                    self.labels['meta.description'] if self.path == '/' else
                                    self.translate(attrs['content']))
                raw = attr(raw, 'content', self.description)
            elif key in ('og:title', 'twitter:title'):
                raw = attr(raw, 'content', self.title)
            elif key in ('og:description', 'twitter:description'):
                raw = attr(raw, 'content', self.description)
            elif key == 'og:url':
                raw = attr(raw, 'content', self.url)
            elif key == 'og:image':
                self.image = attrs['content']
        for pair in attrs.get('data-i18n-attr', '').split(','):
            if pair:
                name, key = pair.strip().split(':', 1)
                raw = attr(raw, name, self.labels[key])
        for name in ('href', 'src', 'poster'):
            value = attrs.get(name, '')
            if not value or value.startswith(('#', 'https:', 'http:', 'data:', 'mailto:')):
                continue
            dest = urljoin(self.path, value)
            if dest.endswith(('.js', '.css')):
                dest = asset_url(dest)
            if tag == 'a' and dest.split('#')[0].endswith('/'):
                dest = route(self.lang, dest)
                if 'hreflang' in attrs:
                    raw = attr(raw, 'hreflang', self.lang)
            raw = attr(raw, name, dest)
        if 'data-lang-option' in attrs:
            raw = attr(raw, 'aria-selected', str(attrs['data-lang-option'] == self.lang).lower())
        if tag == 'option' and attrs.get('value') == self.lang and self.stack[-1][1].get('id') == 'lang-select':
            raw = raw[:-1] + ' selected>'
        if tag == 'nav' and self.guide is not None:
            raw = attr(raw, 'aria-label', self.labels['nav.primary'])
        if attrs.get('id') == 'calculator':
            for name, message in {'invalid': 'Enter a nonnegative cost and whole, nonnegative line counts.',
                                  'empty': 'No changed lines. Report total spend only.',
                                  'overflow': 'Cost is too large to calculate.'}.items():
                raw = attr(raw, 'data-' + name, self.translate(message))
            rate = self.translate('per 100 changed lines')
            raw = attr(raw, 'data-rate', rate if '{cost}' in rate else '{cost} ' + rate)
        if single:
            self.out.append(raw)
        else:
            self.stack.append((tag, attrs, raw, self.out, self.slots))
            self.out, self.slots = [], {}

    def handle_endtag(self, tag):
        opened, attrs, raw, parent, slots = self.stack.pop()
        if tag != opened:
            raise ValueError(f'Expected </{opened}>, got </{tag}> at {self.getpos()}')
        body = ''.join(self.out)
        key = attrs.get('data-i18n') or attrs.get('data-static-i18n')
        if key:
            body = escape(self.labels[key], quote=False)
            for name, child in self.slots.items():
                marker = '{' + name + '}'
                if marker not in body:
                    raise ValueError(f'{self.lang}: {key} lacks {marker}')
                body = body.replace(marker, child)
            if key.startswith(('faq.a', 'faq.q')):
                self.faq[key] = unescape(re.sub('<[^>]*>', '', body))
        if 'data-lang-code' in attrs:
            body = '中文' if self.lang == 'zh' else self.lang.upper()
        if tag == 'title':
            if self.path == '/demo/':
                body = escape(self.labels['page.title_demo'])
            self.title = unescape(body)
        if tag == 'h1':
            self.heading = unescape(body)
        if attrs.get('type') == 'application/ld+json':
            self.schema = json.loads(body)
            parent.append('<!--SCHEMA-->')
            self.out, self.slots = parent, slots
            return
        if tag == 'head':
            body = body.rstrip() + '\n  <!--SEO-->\n'
        rendered = raw + body + f'</{tag}>'
        if 'data-i18n-slot' in attrs:
            slots[attrs['data-i18n-slot']] = rendered
        if tag == 'nav' and self.guide is not None:
            links = []
            for code in LANGS:
                selected = ' aria-current="page"' if code == self.lang else ''
                label = '中文' if code == 'zh' else code.upper()
                links.append(f'<a href="{route(code, self.path)}" hreflang="{code}" lang="{code}"{selected}>{label}</a>')
            rendered += f'\n  <div class="languages" role="group" aria-label="{escape(self.labels["lang.label"])}">' + ''.join(links) + '</div>'
        parent.append(rendered)
        self.out, self.slots = parent, slots

    def structured_data(self):
        software = {'@id': ORIGIN + route(self.lang, '/') + '#software'}
        website = {'@id': ORIGIN + '/#website'}
        if self.path == '/demo/':
            return {'@context': 'https://schema.org', '@type': 'WebPage', 'url': self.url,
                    'isPartOf': website, 'about': software, 'inLanguage': self.lang, 'name': self.title,
                    'description': self.description, 'image': self.image}
        if self.guide is not None:
            self.schema.update(inLanguage=self.lang, headline=self.heading, mainEntityOfPage=self.url,
                               isPartOf=website, mentions=software, description=self.description)
            return self.schema
        for item in self.schema['@graph']:
            kind = item['@type']
            if kind == 'WebSite':
                item['inLanguage'] = list(LANGS)
                continue
            if 'about' in item:
                item['about'] = software
            item['@id'] = self.url + '#' + item['@id'].split('#')[1]
            item['inLanguage'] = self.lang
            if kind == 'SoftwareApplication':
                item.update(url=self.url, description=self.description,
                            featureList=[self.labels[k] for k in ('guides.usage', 'guides.pr', 'alt.r2Feature')])
                for offer in item['offers']:
                    offer['url'] = self.url + ('#install' if offer['name'] == 'Core (MIT)' else '#pricing')
                    if offer['name'] == 'Core (MIT)':
                        offer['description'] = self.labels['pricing.core.for']
                    else:
                        billing = 'pricing.billMonth' if 'priceSpecification' in offer else 'pricing.billOnce'
                        offer.update(name='Pro · ' + self.labels[billing], description=self.labels['pricing.pro.for'])
            elif kind == 'VideoObject':
                item.update(name=self.labels['demo.aria'], description=self.labels['demo.description'])
            elif kind == 'FAQPage':
                item['mainEntity'] = [{'@type': 'Question', 'name': self.faq[k], 'acceptedAnswer':
                                       {'@type': 'Answer', 'text': self.faq[k.replace('faq.q', 'faq.a')]}}
                                      for k in self.faq if k.startswith('faq.q')]
        return self.schema

    def render(self, source):
        self.feed(source)
        self.close()
        if self.stack:
            raise ValueError('Unclosed HTML element')
        head = [f'<link rel="alternate" hreflang="{code}" href="{ORIGIN}{route(code, self.path)}">' for code in LANGS]
        head += [f'<link rel="alternate" hreflang="x-default" href="{ORIGIN}{self.path}">',
                 f'<meta property="og:locale" content="{LANGS[self.lang]}">']
        if self.path != '/':
            for name, text in [('title', self.title), ('description', self.description), ('image', self.image)]:
                head.append(f'<meta name="twitter:{name}" content="{escape(text)}">')
        if self.guide is not None:
            alt = escape(self.labels['meta.ogAlt'])
            head += [f'<meta property="og:image:alt" content="{alt}">',
                     f'<meta name="twitter:image:alt" content="{alt}">']
        data = json.dumps(self.structured_data(), ensure_ascii=False, indent=2).replace('<', '\\u003c')
        schema = f'<script type="application/ld+json">\n{data}\n  </script>'
        if self.schema is None:
            head.append(schema)
        return ''.join(self.out).replace('<!--SEO-->', '\n  '.join(head)).replace('<!--SCHEMA-->', schema)


def main():
    home = dictionary(SITE / 'i18n.js')
    dashboard = dictionary(SITE / 'demo/i18n.js')
    pages = {'/demo/': Path('dist/demo-template.html').read_text()}
    for template in sorted((SOURCE / 'templates').glob('*.html')):
        path = '/' if template.stem == 'home' else f'/guides/{template.stem}/'
        pages[path] = template.read_text()
    sitemap = ['<?xml version="1.0" encoding="UTF-8"?>', '<urlset xmlns="http://www.sitemaps.org/schemas/sitemap/0.9">']
    outputs = {}
    titles = {}
    for lang in LANGS:
        translations = {} if lang == 'en' else json.loads((SOURCE / 'locales' / f'{lang}.json').read_text())
        directory, articles = guide_pages(lang, home[lang], translations)
        for path, source in (pages | articles).items():
            guide = None
            if path == '/':
                source = source.replace('<!--GUIDES-->', directory)
            elif path.startswith('/guides/'):
                guide = {} if path in articles else translations
            labels = home[lang]
            if path == '/demo/':
                labels = dashboard[lang] | {'nav.pricing': labels['nav.pricing'], 'nav.install': labels['nav.install']}
            page = Page(path, lang, labels, guide)
            outputs[SITE / route(lang, path).strip('/') / 'index.html'] = page.render(source)
            title = page.title.strip()
            if not title or len(title) >= 70:
                raise ValueError(f'{page.url}: expected a title of 1–69 characters, got {len(title)}: {title}')
            if title in titles:
                raise ValueError(f'Duplicate title for {page.url} and {titles[title]}: {title}')
            titles[title] = page.url
            sitemap.append(f'  <url><loc>{page.url}</loc></url>')
    for file, html in outputs.items():
        file.parent.mkdir(parents=True, exist_ok=True)
        file.write_text(html)
    (SITE / 'sitemap.xml').write_text('\n'.join(sitemap + ['</urlset>', '']))


if __name__ == '__main__':
    main()
