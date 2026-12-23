"""Static guide navigation, localized articles and browser-only cost tools."""
import json
from html import escape
from pathlib import Path
from string import Template

ROOT = Path(__file__).parent
COPY = json.loads((ROOT / 'tools.json').read_text())
ARTICLES = {file.stem: json.loads(file.read_text()) for file in sorted((ROOT / 'articles').glob('*.json'))}
SHELL = Template((ROOT / 'article.html').read_text())
TOOLS = {
    'claude-code-cost-calculator': 'claude',
    'codex-token-cost-calculator': 'codex',
    'claude-code-vs-codex-cost': 'compare',
    'ai-coding-budget-tracker': 'budget',
}
GROUPS = (
    ('claude-code-cost-calculator', 'codex-token-cost-calculator', 'ai-cost-per-pull-request'),
    ('claude-code-vs-codex-cost', 'gitspend-vs-ccusage', 'gitspend-vs-tokscale'),
    ('claude-code-codex-usage', 'ai-coding-budget-tracker', 'reduce-ai-coding-costs'),
)
# Standard text USD / million, in the same order as the displayed rate legend.
RATES = {
    'claude': {
        'Sonnet 5.6': [2, 0.1, 10, 2.5, 4],
        'Opus 5.6': [4, 0.2, 20, 5, 8],
        'Sonnet 4.6': [3, 0.3, 15, 3.75, 6],
    },
    'codex': {'GPT-5.4': [2.5, 0.25, 15], 'GPT-5.4 mini': [0.75, 0.075, 4.5]},
}
SOURCES = {
    'claude': '<a href="https://platform.claude.com/docs/en/about-claude/pricing">Anthropic</a>',
    'codex': '<a href="https://developers.openai.com/api/docs/models/gpt-5.4">GPT-5.4</a> · '
             '<a href="https://developers.openai.com/api/docs/models/gpt-5.4-mini">GPT-5.4 mini</a>',
}


def estimator(kind, text):
    providers = {'compare': ('claude', 'codex'), 'budget': ()}.get(kind, (kind,))
    fields = {'input': 100000, 'cached': 40000, 'output': 10000}
    if kind == 'budget':
        fields = {'limit': 300, 'spent': 120, 'days': 30, 'elapsed': 10}
    elif kind == 'claude':
        fields.update(short=0, long=0)
    controls = []
    for key, value in fields.items():
        money = key in ('limit', 'spent')
        step, mode = ('0.01', 'decimal') if money else ('1', 'numeric')
        controls.append(f'<label>{text[key]}<input type="number" name="{key}" inputmode="{mode}" '
                        f'min="0" step="{step}" value="{value}" required></label>')
    models = []
    for provider in providers:
        options = ''.join(f'<option data-rates="{json.dumps(rates)}">{name}</option>'
                          for name, rates in RATES[provider].items())
        models.append(f'<label>{provider.title()}<select name="{provider}">{options}</select></label>')
    names = ['fresh', 'cached', 'output', 'short', 'long']
    if kind == 'budget':
        names = ['projected', 'daily', 'over']
    data = {key: text[key] for key in names + ['estimate', 'invalid', 'badCache', 'badDays', 'context', 'rates']}
    refs = ' · '.join(SOURCES[provider] for provider in providers)
    note = text['note'] if providers else text['local']
    if refs:
        note += f' {text["source"]} (2026-12-23): {refs}.'
    catalog = ''
    if 'claude' in providers:
        catalog = f'''
      <details class="fineprint"><summary>{escape(text['catalog'])}</summary>
        <pre><code>gitspend pricing sync
gitspend pricing show claude-sonnet-5-6
gitspend pricing show claude-opus-5-6</code></pre>
      </details>'''
    return f'''<form id="estimator" data-labels="{escape(json.dumps(data, ensure_ascii=False))}" aria-labelledby="page-title">
        <div class="fields models">{''.join(models)}</div>
        <div class="fields">{''.join(controls)}</div>
        <output aria-live="polite" aria-atomic="true"></output>
        <button type="reset">{text['reset']}</button>
      </form>
      <p class="fineprint">{note}</p>{catalog}
      <script src="/guides/estimate.js" defer></script>'''


def guide_pages(lang, labels, translations):
    text = COPY[lang]
    articles = {slug: content[lang] for slug, content in ARTICLES.items()}
    for slug, kind in TOOLS.items():
        if kind == 'budget':
            continue
        title, heading, description, intro, subhead, example = text[kind]
        articles[slug] = dict(title=title, heading=heading, description=description,
                              body=f'<h2>{escape(subhead)}</h2><p>{escape(example)}</p>', intro=intro)
    titles = {slug: article['title'] for slug, article in articles.items()}
    titles['claude-code-codex-usage'] = labels['guides.usage']
    titles['ai-cost-per-pull-request'] = labels['guides.pr']

    def link(slug):
        return f'<a href="/guides/{slug}/">{escape(titles[slug])}</a>'

    groups = []
    for heading, group in zip(text['groups'], GROUPS, strict=True):
        items = ''.join(f'<li>{link(slug)}</li>' for slug in group)
        groups.append(f'<div><h3>{escape(heading)}</h3><ul>{items}</ul></div>')
    directory = '<div class="guide-directory">' + ''.join(groups) + '</div>'
    pages = {}
    for slug, article in articles.items():
        recommendations = next(group for group in GROUPS if slug in group)
        related = ''.join(f'<li>{link(other)}</li>' for other in recommendations if other != slug)
        title = article['title']
        if 'gitspend' not in title.casefold():
            title += ' | gitspend'
        pages[f'/guides/{slug}/'] = SHELL.substitute(
            title=escape(title), heading=escape(article['heading']),
            description=escape(article['description']),
            intro=f'<p>{escape(article["intro"])}</p>' if 'intro' in article else '',
            tool=estimator(TOOLS[slug], text) if slug in TOOLS else '',
            body=article['body'], related=related, next=escape(text['next']),
            guides=escape(labels['guides.label']), demo=escape(translations.get('Try the demo', 'Try the demo')),
            install=escape(translations.get('Install CLI', 'Install CLI')),
        )
    return directory, pages
