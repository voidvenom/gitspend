# Python 3, compare-catalog.py, scheduled refresh of the embedded gitspend catalog.
import argparse
import json
import math
from collections import Counter
from pathlib import Path

from guides import RATES

BASE = Path('internal/pricing/catalog.json')
PRICE_FIELDS = ('input_per_1m', 'cache_read_per_1m', 'output_per_1m', 'cache_write_per_1m')


def compare(current, candidate):
    if candidate['schema_version'] != current['schema_version'] or candidate['sources'] != current['sources']:
        raise ValueError('Unexpected pricing schema or feeds')
    old, new = current['models'], candidate['models']
    previous = Counter(row['source'] for row in old.values())
    counts = Counter(row['source'] for row in new.values())
    if counts.keys() != previous.keys() or any(counts[s] < previous[s] * 0.9 for s in previous):
        raise ValueError('Incomplete feed: a source lost more than 10% of its entries or changed')
    for row in new.values():
        if set(row) - {'source', *PRICE_FIELDS}:
            raise ValueError('Unrecognized catalog field')
        for field in PRICE_FIELDS:
            n = row.get(field, 0)
            if type(n) not in (int, float) or not math.isfinite(n) or n < 0:
                raise ValueError('Invalid rate')
        if not row.get('input_per_1m') or not row.get('output_per_1m'):
            raise ValueError('Missing input or output price')
    # The CLI has a single cache-write bucket; the guide also prices 1-hour writes.
    for provider, models in RATES.items():
        for label, rates in models.items():
            name = label.lower().replace(' ', '-')
            if provider == 'claude':
                name = 'claude-' + name.replace('.', '-')
            entry = new.get(name, {})
            if [entry.get(k, 0) for k in PRICE_FIELDS[:len(rates)]] != rates[:len(PRICE_FIELDS)]:
                raise ValueError(f'Check calculator rates against provider documentation: {label}')
    return {
        'added': sorted(new.keys() - old.keys()),
        'changed': sorted(k for k in old.keys() & new.keys() if old[k] != new[k]),
        'removed': sorted(old.keys() - new.keys()),
    }


if __name__ == '__main__':
    parser = argparse.ArgumentParser()
    parser.add_argument('candidate', type=Path)
    args = parser.parse_args()
    if args.candidate.stat().st_size > 32 * 1024 * 1024:
        raise ValueError('Catalog exceeds the CLI size limit')
    changes = compare(json.loads(BASE.read_bytes()), json.loads(args.candidate.read_bytes()))
    args.candidate.with_name('changes.json').write_text(json.dumps(changes, indent=2) + '\n')
    for group, keys in changes.items():
        print(f'- {group}: {len(keys)}')
