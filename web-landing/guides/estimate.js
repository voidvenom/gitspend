(() => {
  'use strict';
  const form = document.getElementById('estimator');
  const result = form.querySelector('output');
  const labels = JSON.parse(form.dataset.labels);
  const inputs = [...form.querySelectorAll('input')];
  const models = [...form.querySelectorAll('select')];
  const lang = document.documentElement.lang;
  const currency = new Intl.NumberFormat(lang, {
    style: 'currency', currency: 'USD', maximumFractionDigits: models.length ? 8 : 2
  });
  const rate = new Intl.NumberFormat(lang, { maximumFractionDigits: 4 });

  function span(className, text) {
    const node = document.createElement('span');
    node.className = className;
    node.textContent = text;
    return node;
  }

  function error(message) {
    result.classList.add('error');
    result.textContent = message;
  }

  function total(label, value) {
    const line = span('estimate', label);
    line.append(span('amount', currency.format(value)));
    return line;
  }

  function budget({ limit, spent, days, elapsed }) {
    if (days < 28 || days > 31 || elapsed < 1 || elapsed > days) return error(labels.badDays);
    const remaining = days - elapsed;
    const projected = Math.round(Math.round(spent * 100) * days / elapsed) / 100;
    result.append(total(labels.projected, projected));
    if (remaining > 0) {
      result.append(total(labels.daily, Math.max(0, limit - spent) / remaining));
    }
    if (projected > limit) result.append(total(labels.over, projected - limit));
  }

  function tokens({ input, cached, output, short = 0, long = 0 }) {
    if (cached > input) return error(labels.badCache);
    if (input > 272000 && models.some(model => model.value === 'GPT-5.4')) return error(labels.context);
    const counts = [input - cached, cached, output, short, long];
    const buckets = ['fresh', 'cached', 'output', 'short', 'long'];
    for (const model of models) {
      const prices = JSON.parse(model.selectedOptions[0].dataset.rates);
      const costs = prices.map((price, i) => price * counts[i] / 1e6);
      const line = total(`${labels.estimate} · ${model.value}`, costs.reduce((a, b) => a + b, 0));
      line.append(span('rates', labels.rates));
      costs.forEach((value, i) => {
        if (i >= 3 && !form.elements[buckets[i]]) return;
        const detail = span('detail', `${labels[buckets[i]]} × ${rate.format(prices[i])}`);
        detail.append(span('subtotal', currency.format(value)));
        line.append(detail);
      });
      result.append(line);
    }
  }

  function update() {
    result.replaceChildren();
    result.classList.remove('error');
    const values = {};
    for (const input of inputs) {
      const value = input.valueAsNumber;
      if (!input.validity.valid || !Number.isFinite(value) || value > Number.MAX_SAFE_INTEGER / 100) {
        return error(labels.invalid);
      }
      values[input.name] = value;
    }
    if (models.length) tokens(values);
    else budget(values);
  }

  form.addEventListener('input', update);
  form.addEventListener('reset', () => queueMicrotask(update));
  form.addEventListener('submit', event => event.preventDefault());
  update();
})();
