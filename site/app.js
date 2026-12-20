// Interactive CLI tabs, clipboard copy, and searchable FAQ filters.
(function () {
  // Tabs
  document.querySelectorAll('[data-tabs]').forEach((container) => {
    const tabs = Array.from(container.querySelectorAll('[role="tab"]'));
    const output = container.querySelector('[data-command-output]');
    if (!tabs.length || !output) return;

    function activate(tab, focusTab) {
      tabs.forEach((candidate) => {
        const selected = candidate === tab;
        candidate.setAttribute('aria-selected', selected ? 'true' : 'false');
        candidate.setAttribute('tabindex', selected ? '0' : '-1');
      });
      const tpl = container.querySelector(`template[data-panel="${tab.dataset.target}"]`);
      if (tpl) output.textContent = tpl.content.textContent.trim();
      if (focusTab) tab.focus();
    }

    tabs.forEach((tab, index) => {
      tab.addEventListener('click', () => activate(tab, false));
      tab.addEventListener('keydown', (event) => {
        if (event.key === 'ArrowRight') {
          event.preventDefault();
          activate(tabs[(index + 1) % tabs.length], true);
        } else if (event.key === 'ArrowLeft') {
          event.preventDefault();
          activate(tabs[(index - 1 + tabs.length) % tabs.length], true);
        } else if (event.key === 'Home') {
          event.preventDefault();
          activate(tabs[0], true);
        } else if (event.key === 'End') {
          event.preventDefault();
          activate(tabs[tabs.length - 1], true);
        }
      });
    });

    const initial = tabs.find((t) => t.getAttribute('aria-selected') === 'true') || tabs[0];
    activate(initial, false);

    const copyBtn = container.querySelector('[data-copy]');
    if (copyBtn) {
      const idleLabel = copyBtn.textContent;
      const doneLabel = copyBtn.dataset.copiedLabel || 'Copied';
      copyBtn.addEventListener('click', async () => {
        try {
          await navigator.clipboard.writeText(output.textContent || '');
          copyBtn.textContent = doneLabel;
          setTimeout(() => { copyBtn.textContent = idleLabel; }, 1400);
        } catch {
          copyBtn.textContent = idleLabel;
        }
      });
    }
  });

  // Searchable FAQ
  document.querySelectorAll('[data-faq]').forEach((root) => {
    const search = root.querySelector('[data-faq-search]');
    const filters = Array.from(root.querySelectorAll('[data-faq-filter]'));
    const items = Array.from(root.querySelectorAll('.faq-item'));
    const empty = root.querySelector('[data-faq-empty]');
    let category = 'all';

    function apply() {
      const q = (search?.value || '').trim().toLowerCase();
      let shown = 0;
      items.forEach((item) => {
        const cat = item.dataset.category || '';
        const text = item.textContent.toLowerCase();
        const visible = (category === 'all' || cat === category) && (!q || text.includes(q));
        item.hidden = !visible;
        if (visible) shown += 1;
      });
      if (empty) empty.hidden = shown > 0;
    }

    filters.forEach((btn) => {
      btn.addEventListener('click', () => {
        category = btn.dataset.faqFilter || 'all';
        filters.forEach((b) => b.setAttribute('aria-pressed', b === btn ? 'true' : 'false'));
        apply();
      });
    });
    if (search) search.addEventListener('input', apply);
    apply();
  });
})();
