(() => {
  'use strict';
  const form = document.getElementById('calculator');
  const result = form.querySelector('output');
  const dollars = new Intl.NumberFormat(document.documentElement.lang, { style: 'currency', currency: 'USD' });
  const messages = form.dataset;

  function calculate() {
    const { spend, added, deleted } = form.elements;
    const lines = added.valueAsNumber + deleted.valueAsNumber;
    if (!form.checkValidity() || !Number.isSafeInteger(lines)) {
      result.value = messages.invalid;
      return;
    }
    if (!lines) {
      result.value = messages.empty;
      return;
    }
    const rate = spend.valueAsNumber / lines * 100;
    result.value = Number.isFinite(rate)
      ? messages.rate.replace('{cost}', () => dollars.format(rate))
      : messages.overflow;
  }

  form.addEventListener('input', calculate);
  form.addEventListener('reset', () => queueMicrotask(calculate));
  form.addEventListener('submit', event => event.preventDefault());
  calculate();
})();
