// Interactive CLI tabs with GPU-composited sliding indicator, safe syntax highlighting,
// clipboard copy with icon transition & live announcements, smooth interruptible FAQ
// accordions, searchable FAQ filters, and accessible mobile navigation.
(function () {
  'use strict';

  document.documentElement.classList.add('js-enhanced');

  const motionQuery = window.matchMedia('(prefers-reduced-motion: reduce)');
  function prefersReducedMotion() {
    return motionQuery.matches;
  }

  // Safe DOM syntax highlighting for CLI commands (preserves raw textContent verbatim).
  function renderHighlightedCommand(codeEl, rawText) {
    const frag = document.createDocumentFragment();
    const lines = rawText.split('\n');

    lines.forEach((line, lineIndex) => {
      if (lineIndex > 0) {
        frag.appendChild(document.createTextNode('\n'));
      }

      if (/^\s*#/.test(line)) {
        const span = document.createElement('span');
        span.className = 'tok-comment';
        span.textContent = line;
        frag.appendChild(span);
        return;
      }

      // Tokenize preserving every whitespace and character verbatim.
      const tokenRe = /("[^"]*")|(--[a-zA-Z0-9_-]+(?:=[^\s]+)?)|(\s--(?=\s|$))|(\\$)|(\b(?:agentscreen|chromium)\b)/g;
      let lastIndex = 0;
      let match;

      while ((match = tokenRe.exec(line)) !== null) {
        if (match.index > lastIndex) {
          frag.appendChild(document.createTextNode(line.slice(lastIndex, match.index)));
        }

        const token = match[0];
        if (match[3]) {
          // Leading space before "--"
          frag.appendChild(document.createTextNode(token[0]));
          const op = document.createElement('span');
          op.className = 'tok-op';
          op.textContent = token.slice(1);
          frag.appendChild(op);
        } else {
          const span = document.createElement('span');
          if (match[1]) span.className = 'tok-str';
          else if (match[2]) span.className = 'tok-flag';
          else if (match[4]) span.className = 'tok-op';
          else span.className = 'tok-cmd';
          span.textContent = token;
          frag.appendChild(span);
        }

        lastIndex = tokenRe.lastIndex;
      }

      if (lastIndex < line.length) {
        frag.appendChild(document.createTextNode(line.slice(lastIndex)));
      }
    });

    codeEl.textContent = '';
    codeEl.appendChild(frag);
  }

  // Fallback clipboard copy for insecure / restricted contexts.
  async function copyText(text) {
    if (navigator.clipboard && typeof navigator.clipboard.writeText === 'function') {
      try {
        await navigator.clipboard.writeText(text);
        return true;
      } catch {
        // Fall through to textarea fallback.
      }
    }

    const activeBefore = document.activeElement;
    const textarea = document.createElement('textarea');
    textarea.value = text;
    textarea.setAttribute('readonly', '');
    textarea.style.position = 'fixed';
    textarea.style.top = '-9999px';
    textarea.style.left = '-9999px';
    textarea.style.opacity = '0';
    document.body.appendChild(textarea);

    let ok = false;
    try {
      textarea.select();
      textarea.setSelectionRange(0, text.length);
      ok = document.execCommand('copy');
    } catch {
      ok = false;
    } finally {
      document.body.removeChild(textarea);
      if (activeBefore && typeof activeBefore.focus === 'function') {
        activeBefore.focus({ preventScroll: true });
      }
    }
    return ok;
  }

  // 1. Accessible Mobile Navigation
  document.querySelectorAll('[data-nav-toggle]').forEach((toggle) => {
    const controlsId = toggle.getAttribute('aria-controls');
    const menu = controlsId ? document.getElementById(controlsId) : null;
    if (!menu) return;

    const openLabel = toggle.dataset.openLabel || toggle.getAttribute('aria-label') || 'Open navigation menu';
    const closeLabel = toggle.dataset.closeLabel || 'Close navigation menu';
    let closeTimer = null;
    let isOpen = false;

    function openMenu() {
      if (isOpen) return;
      isOpen = true;
      if (closeTimer) {
        clearTimeout(closeTimer);
        closeTimer = null;
      }
      toggle.setAttribute('aria-expanded', 'true');
      toggle.setAttribute('aria-label', closeLabel);
      if (menu.hidden) {
        menu.hidden = false;
        if (!prefersReducedMotion()) {
          // Commit initial closed styles so the enter transition animates from frame 1.
          void menu.offsetHeight;
        }
      }
      menu.classList.add('is-open');
    }

    function closeMenu(returnFocus) {
      if (!isOpen && menu.hidden) return;
      isOpen = false;
      if (closeTimer) {
        clearTimeout(closeTimer);
        closeTimer = null;
      }
      toggle.setAttribute('aria-expanded', 'false');
      toggle.setAttribute('aria-label', openLabel);
      menu.classList.remove('is-open');

      if (prefersReducedMotion()) {
        menu.hidden = true;
      } else {
        closeTimer = setTimeout(() => {
          closeTimer = null;
          if (!isOpen) menu.hidden = true;
        }, 160);
      }

      if (returnFocus) {
        toggle.focus();
      }
    }

    toggle.addEventListener('click', () => {
      if (isOpen) closeMenu(false);
      else openMenu();
    });

    menu.querySelectorAll('a').forEach((link) => {
      link.addEventListener('click', () => closeMenu(false));
    });

    document.addEventListener('keydown', (event) => {
      if (event.key === 'Escape' && isOpen) {
        event.preventDefault();
        closeMenu(true);
      }
    });

    document.addEventListener('click', (event) => {
      if (!isOpen) return;
      const target = event.target;
      if (target instanceof Node && !menu.contains(target) && !toggle.contains(target)) {
        closeMenu(false);
      }
    });

    const desktopQuery = window.matchMedia('(min-width: 901px)');
    const handleDesktopChange = (e) => {
      if (e.matches && isOpen) closeMenu(false);
    };
    if (typeof desktopQuery.addEventListener === 'function') {
      desktopQuery.addEventListener('change', handleDesktopChange);
    }
  });

  // 2. Interactive CLI / MCP Tabs & Clipboard Copy
  document.querySelectorAll('[data-tabs]').forEach((container) => {
    const tablist = container.querySelector('[role="tablist"]');
    const tablistWrap = container.querySelector('[data-tablist-wrap]');
    const indicator = container.querySelector('[data-tab-indicator]');
    const panel = container.querySelector('[role="tabpanel"]');
    const tabs = Array.from(container.querySelectorAll('[role="tab"]'));
    const output = container.querySelector('[data-command-output]');
    if (!tabs.length || !output) return;

    let activeTab = tabs.find((t) => t.getAttribute('aria-selected') === 'true') || tabs[0];
    let currentRawCommand = (output.textContent || '').trim();

    function updateOverflowMask() {
      if (!tablist || !tablistWrap) return;
      const hasRightOverflow = tablist.scrollWidth - tablist.clientWidth - tablist.scrollLeft > 4;
      tablistWrap.dataset.overflowRight = hasRightOverflow ? 'true' : 'false';
    }

    function positionIndicator(tab) {
      if (!indicator || !tablist || !tab) return;
      const x = tab.offsetLeft;
      const w = tab.offsetWidth;
      indicator.style.transform = `translateX(${x}px) scaleX(${w})`;
      tablist.classList.add('has-indicator');
    }

    function activate(tab, options) {
      const opts = options || {};
      activeTab = tab;

      tabs.forEach((candidate) => {
        const selected = candidate === tab;
        candidate.setAttribute('aria-selected', selected ? 'true' : 'false');
        candidate.setAttribute('tabindex', selected ? '0' : '-1');
      });

      if (panel && tab.id) {
        panel.setAttribute('aria-labelledby', tab.id);
      }

      const tpl = container.querySelector(`template[data-panel="${tab.dataset.target}"]`);
      if (tpl) {
        currentRawCommand = tpl.content.textContent.trim();
        renderHighlightedCommand(output, currentRawCommand);
      }

      positionIndicator(tab);

      if (opts.scrollIntoView && tablist) {
        tab.scrollIntoView({
          behavior: prefersReducedMotion() ? 'auto' : 'smooth',
          block: 'nearest',
          inline: 'nearest',
        });
      }

      if (opts.focusTab) {
        tab.focus();
      }

      updateOverflowMask();
    }

    tabs.forEach((tab, index) => {
      tab.addEventListener('click', () => activate(tab, { focusTab: false, scrollIntoView: true }));
      tab.addEventListener('keydown', (event) => {
        if (event.key === 'ArrowRight') {
          event.preventDefault();
          activate(tabs[(index + 1) % tabs.length], { focusTab: true, scrollIntoView: true });
        } else if (event.key === 'ArrowLeft') {
          event.preventDefault();
          activate(tabs[(index - 1 + tabs.length) % tabs.length], { focusTab: true, scrollIntoView: true });
        } else if (event.key === 'Home') {
          event.preventDefault();
          activate(tabs[0], { focusTab: true, scrollIntoView: true });
        } else if (event.key === 'End') {
          event.preventDefault();
          activate(tabs[tabs.length - 1], { focusTab: true, scrollIntoView: true });
        }
      });
    });

    activate(activeTab, { focusTab: false, scrollIntoView: false });

    if (tablist) {
      // Enable smooth indicator transition only after initial position settles.
      requestAnimationFrame(() => {
        tablist.classList.add('is-ready');
      });
      tablist.addEventListener('scroll', updateOverflowMask, { passive: true });
      if (typeof ResizeObserver === 'function') {
        const ro = new ResizeObserver(() => {
          positionIndicator(activeTab);
          updateOverflowMask();
        });
        ro.observe(tablist);
      } else {
        window.addEventListener('resize', () => {
          positionIndicator(activeTab);
          updateOverflowMask();
        });
      }
      if (document.fonts && document.fonts.ready) {
        document.fonts.ready.then(() => {
          positionIndicator(activeTab);
          updateOverflowMask();
        });
      }
    }

    // Clipboard copy with grid-stacked icon swap, clearTimeout race fix, and live region.
    const copyBtn = container.querySelector('[data-copy]');
    if (copyBtn) {
      const labelEl = copyBtn.querySelector('[data-copy-label]');
      const copyIcon = copyBtn.querySelector('[data-icon="copy"]');
      const checkIcon = copyBtn.querySelector('[data-icon="check"]');
      const statusEl = container.querySelector('[data-copy-status]');
      const idleLabel = (labelEl ? labelEl.textContent : copyBtn.textContent).trim();
      const doneLabel = copyBtn.dataset.copiedLabel || 'Copied';
      const failedLabel = copyBtn.dataset.failedLabel || idleLabel;
      const announceDone = copyBtn.dataset.copiedAnnounce || doneLabel;
      let resetTimer = null;
      let copySeq = 0;

      function setCopyVisual(copied, labelText) {
        copyBtn.classList.toggle('is-copied', copied);
        if (labelEl) labelEl.textContent = labelText;
        else copyBtn.textContent = labelText;
        if (copyIcon) copyIcon.dataset.state = copied ? 'hidden' : 'visible';
        if (checkIcon) checkIcon.dataset.state = copied ? 'visible' : 'hidden';
      }

      function scheduleReset(seq) {
        if (resetTimer) {
          clearTimeout(resetTimer);
          resetTimer = null;
        }
        resetTimer = setTimeout(() => {
          resetTimer = null;
          if (seq === copySeq) {
            setCopyVisual(false, idleLabel);
          }
        }, 1600);
      }

      copyBtn.addEventListener('click', async () => {
        const seq = ++copySeq;
        if (resetTimer) {
          clearTimeout(resetTimer);
          resetTimer = null;
        }
        const ok = await copyText(currentRawCommand || output.textContent || '');
        if (seq !== copySeq) return;
        if (ok) {
          setCopyVisual(true, doneLabel);
          if (statusEl) {
            statusEl.textContent = '';
            requestAnimationFrame(() => {
              if (seq === copySeq) statusEl.textContent = announceDone;
            });
          }
          scheduleReset(seq);
        } else {
          setCopyVisual(false, failedLabel);
          if (statusEl) statusEl.textContent = failedLabel;
          scheduleReset(seq);
        }
      });
    }
  });

  // 3. Smooth, 100% Interruptible FAQ Accordions (All 4 Pages)
  document.querySelectorAll('details.faq-item').forEach((details) => {
    const summary = details.querySelector(':scope > summary');
    const body = details.querySelector(':scope > .faq-body');
    if (!summary || !body) return;

    let closeTimer = null;
    details.dataset.state = details.open ? 'open' : 'closed';

    summary.addEventListener('click', (event) => {
      event.preventDefault();

      if (closeTimer) {
        clearTimeout(closeTimer);
        closeTimer = null;
      }

      const isCurrentlyOpen = details.dataset.state === 'open';
      if (isCurrentlyOpen) {
        details.dataset.state = 'closed';
        if (prefersReducedMotion()) {
          details.open = false;
        } else {
          closeTimer = setTimeout(() => {
            closeTimer = null;
            if (details.dataset.state === 'closed') {
              details.open = false;
            }
          }, 170);
        }
      } else {
        if (!details.open) {
          details.open = true;
          // Commit 0fr layout before transitioning to 1fr.
          void body.offsetHeight;
        }
        details.dataset.state = 'open';
      }
    });

    details.addEventListener('toggle', () => {
      if (details.open && details.dataset.state !== 'open' && !closeTimer) {
        details.dataset.state = 'open';
      } else if (!details.open && details.dataset.state !== 'closed') {
        details.dataset.state = 'closed';
      }
    });
  });

  // 4. Searchable FAQ, Live Result Counter & Reset Filters
  document.querySelectorAll('[data-faq]').forEach((root) => {
    const search = root.querySelector('[data-faq-search]');
    const clearBtn = root.querySelector('[data-faq-clear]');
    const filters = Array.from(root.querySelectorAll('[data-faq-filter]'));
    const items = Array.from(root.querySelectorAll('.faq-item'));
    const empty = root.querySelector('[data-faq-empty]');
    const resetBtn = root.querySelector('[data-faq-reset]');
    const countEl = root.querySelector('[data-faq-count]');
    const total = items.length;
    let category = 'all';

    function formatCount(shown) {
      if (!countEl) return;
      const isFiltered = category !== 'all' || Boolean((search && search.value || '').trim());
      const tpl = isFiltered
        ? (countEl.dataset.templateFiltered || 'Showing {shown} of {total} questions')
        : (countEl.dataset.templateAll || 'Showing {total} questions');
      countEl.textContent = tpl
        .replace('{shown}', String(shown))
        .replace('{total}', String(total));
    }

    function apply() {
      const rawValue = search ? search.value : '';
      const q = rawValue.trim().toLowerCase();
      if (clearBtn) clearBtn.hidden = rawValue.length === 0;

      let shown = 0;
      items.forEach((item) => {
        const cat = item.dataset.category || '';
        const text = item.textContent.toLowerCase();
        const visible = (category === 'all' || cat === category) && (!q || text.includes(q));
        item.hidden = !visible;
        if (visible) shown += 1;
      });

      if (empty) empty.hidden = shown > 0;
      formatCount(shown);
    }

    function resetAll(focusSearch) {
      category = 'all';
      if (search) search.value = '';
      filters.forEach((b) => {
        b.setAttribute('aria-pressed', b.dataset.faqFilter === 'all' ? 'true' : 'false');
      });
      apply();
      if (focusSearch && search) search.focus();
    }

    filters.forEach((btn) => {
      btn.addEventListener('click', () => {
        category = btn.dataset.faqFilter || 'all';
        filters.forEach((b) => b.setAttribute('aria-pressed', b === btn ? 'true' : 'false'));
        apply();
      });
    });

    if (search) {
      search.addEventListener('input', apply);
      search.addEventListener('keydown', (event) => {
        if (event.key === 'Escape' && search.value) {
          event.preventDefault();
          search.value = '';
          apply();
        }
      });
    }

    if (clearBtn) {
      clearBtn.addEventListener('click', () => {
        if (search) {
          search.value = '';
          search.focus();
        }
        apply();
      });
    }

    if (resetBtn) {
      resetBtn.addEventListener('click', () => resetAll(true));
    }

    apply();
  });
})();
