(() => {
  'use strict';
  const form = document.getElementById('calculator');
  const result = form.querySelector('output');
  const dollars = new Intl.NumberFormat('en-US', { style: 'currency', currency: 'USD' });

  function calculate() {
    const { spend, added, deleted } = form.elements;
    const lines = added.valueAsNumber + deleted.valueAsNumber;
    if (!form.checkValidity() || !Number.isSafeInteger(lines)) {
      result.value = 'Enter a nonnegative cost and whole, nonnegative line counts.';
      return;
    }
    if (!lines) {
      result.value = 'No changed lines. Report total spend only.';
      return;
    }
    const rate = spend.valueAsNumber / lines * 100;
    result.value = Number.isFinite(rate)
      ? `${dollars.format(rate)} per 100 changed lines`
      : 'Cost is too large to calculate.';
  }

  form.addEventListener('input', calculate);
  form.addEventListener('reset', () => queueMicrotask(calculate));
  form.addEventListener('submit', event => event.preventDefault());
  calculate();
})();
