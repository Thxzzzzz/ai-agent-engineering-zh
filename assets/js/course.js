// AI Agent 工程课程：全站共用的页面骨架与交互组件。
// 页面约定：<body data-page="ch01">，正文写在 <article id="content"> 里；本脚本负责侧边栏、目录、页脚、
// 代码高亮，以及 .anim（分步动画）、.tabs、.quiz、.checklist 等组件。页面专属的交互写在各页自己的 <script> 里，
// 用 Course.ready(fn) 等骨架建好后再执行。
(function () {
  'use strict';

  const store = {
    get(key, fallback) {
      try {
        const v = localStorage.getItem('aec:' + key);
        return v === null ? fallback : JSON.parse(v);
      } catch (_) {
        return fallback;
      }
    },
    set(key, value) {
      try {
        localStorage.setItem('aec:' + key, JSON.stringify(value));
      } catch (_) {
        /* 隐私模式等情况下存不了，页面照常工作 */
      }
    },
  };

  const readyQueue = [];
  let isReady = false;
  const Course = {
    store,
    ready(fn) {
      if (isReady) fn();
      else readyQueue.push(fn);
    },
    el(tag, attrs, children) {
      const node = document.createElement(tag);
      for (const [k, v] of Object.entries(attrs || {})) {
        if (k === 'class') node.className = v;
        else if (k === 'text') node.textContent = v;
        else if (k === 'html') node.innerHTML = v;
        else if (k.startsWith('on')) node.addEventListener(k.slice(2), v);
        else node.setAttribute(k, v);
      }
      for (const c of [].concat(children || [])) node.append(c);
      return node;
    },
    escape(s) {
      return String(s).replace(/[&<>"]/g, (c) => ({ '&': '&amp;', '<': '&lt;', '>': '&gt;', '"': '&quot;' })[c]);
    },
  };
  window.Course = Course;

  const flat = () => (window.COURSE ? window.COURSE.parts.flatMap((p) => p.items) : []);
  const isDone = (id) => store.get('done:' + id, false);
  const countable = () => flat().filter((i) => i.minutes !== undefined);

  // ---------- 骨架 ----------
  function buildLayout() {
    const article = document.getElementById('content');
    if (!article || !window.COURSE) return;
    const pageId = document.body.dataset.page;

    const sidebar = Course.el('aside', { class: 'sidebar', 'aria-label': '课程目录' });
    sidebar.append(
      Course.el('a', { class: 'brand', href: 'index.html' }, [
        Course.el('b', { text: window.COURSE.title }),
        Course.el('span', { text: window.COURSE.subtitle }),
      ]),
      Course.el('div', { class: 'progress-mini', title: '学习进度' }, [Course.el('i')]),
    );
    for (const part of window.COURSE.parts) {
      const box = Course.el('div', { class: 'nav-part' }, [Course.el('div', { text: part.name })]);
      for (const item of part.items) {
        const a = Course.el('a', { href: item.file, 'data-id': item.id }, [
          Course.el('span', { class: 'dot', text: isDone(item.id) ? '✓' : '·' }),
          Course.el('span', { text: item.short || item.title }),
        ]);
        if (item.id === pageId) a.classList.add('active');
        if (isDone(item.id)) a.classList.add('done');
        box.append(a);
      }
      sidebar.append(box);
    }
    const themeBtn = Course.el('button', { class: 'btn small', type: 'button', text: '切换明暗', onclick: toggleTheme });
    sidebar.append(Course.el('div', { class: 'sidebar-tools' }, [themeBtn]));

    // 窄屏顶栏：课程目录、当前页标题、本页目录，底边是阅读进度
    const current = flat().find((i) => i.id === pageId);
    const tocBtn = Course.el('button', {
      class: 'btn small toc-btn',
      type: 'button',
      text: '本页 ▾',
      'aria-label': '打开本页目录',
      onclick: (e) => {
        e.stopPropagation();
        document.body.classList.remove('nav-open');
        document.body.classList.toggle('toc-open');
      },
    });
    const readBar = Course.el('i');
    const topbar = Course.el('div', { class: 'topbar' }, [
      Course.el('button', {
        class: 'btn small nav-btn',
        type: 'button',
        text: '☰ 目录',
        'aria-label': '打开课程目录',
        onclick: (e) => {
          e.stopPropagation();
          document.body.classList.remove('toc-open');
          document.body.classList.toggle('nav-open');
        },
      }),
      Course.el('b', { text: current ? current.short || current.title : window.COURSE.title }),
      tocBtn,
      Course.el('span', { class: 'read-progress', 'aria-hidden': 'true' }, [readBar]),
    ]);
    const closePanels = () => document.body.classList.remove('nav-open', 'toc-open');
    const toc = Course.el('nav', { class: 'toc', 'aria-label': '本页目录' });
    document.addEventListener('click', (e) => {
      if (!sidebar.contains(e.target) && !toc.contains(e.target)) closePanels();
    });
    toc.addEventListener('click', (e) => e.target.closest('a') && document.body.classList.remove('toc-open'));
    addEventListener('keydown', (e) => e.key === 'Escape' && closePanels());

    const main = Course.el('main', { class: 'main' });
    const right = Course.el('div', {}, [topbar, main]);
    const layout = Course.el('div', { class: 'layout' }, [sidebar, right, Course.el('div', { class: 'scrim', 'aria-hidden': 'true' })]);
    article.replaceWith(layout);
    main.append(article, toc);

    if (pageId && pageId !== 'index') article.append(buildChapterEnd(pageId));
    if (!buildToc(article, toc)) tocBtn.remove();
    trackScroll(readBar);
    updateProgress();
    const active = sidebar.querySelector('a.active');
    // 只滚动侧边栏自身，scrollIntoView 会连带滚动整页
    if (active) sidebar.scrollTop = active.offsetTop - sidebar.clientHeight / 2;
  }

  function toggleTheme() {
    const root = document.documentElement;
    const current = root.dataset.theme || (matchMedia('(prefers-color-scheme: dark)').matches ? 'dark' : 'light');
    const next = current === 'dark' ? 'light' : 'dark';
    root.dataset.theme = next;
    store.set('theme', next);
    try {
      localStorage.setItem('aec:theme', next);
    } catch (_) {}
  }

  function buildChapterEnd(pageId) {
    const items = flat();
    const idx = items.findIndex((i) => i.id === pageId);
    const end = Course.el('section', { class: 'chapter-end' });
    const item = items[idx];
    if (item && item.minutes !== undefined) {
      const btn = Course.el('button', { class: 'btn primary', type: 'button' });
      const sync = () => {
        btn.textContent = isDone(pageId) ? '✓ 已完成（点此取消）' : '标记本页为已完成';
        btn.classList.toggle('primary', !isDone(pageId));
      };
      btn.addEventListener('click', () => {
        store.set('done:' + pageId, !isDone(pageId));
        sync();
        updateProgress();
        const link = document.querySelector(`.sidebar a[data-id="${pageId}"]`);
        if (link) {
          link.classList.toggle('done', isDone(pageId));
          link.querySelector('.dot').textContent = isDone(pageId) ? '✓' : '·';
        }
      });
      sync();
      end.append(Course.el('div', { class: 'done-row' }, [btn, Course.el('span', { class: 'pill', text: '进度只保存在你的浏览器里' })]));
    }
    const pager = Course.el('div', { class: 'pager' });
    const prev = items[idx - 1];
    const next = items[idx + 1];
    if (prev) pager.append(Course.el('a', { href: prev.file, class: 'prev' }, [Course.el('small', { text: '← 上一页' }), document.createTextNode(prev.title)]));
    if (next) pager.append(Course.el('a', { href: next.file, class: 'next' }, [Course.el('small', { text: '下一页 →' }), document.createTextNode(next.title)]));
    end.append(pager);
    return end;
  }

  function updateProgress() {
    const all = countable();
    const done = all.filter((i) => isDone(i.id)).length;
    const pct = all.length ? Math.round((done / all.length) * 100) : 0;
    document.querySelectorAll('.progress-mini i, [data-progress-bar]').forEach((b) => (b.style.width = pct + '%'));
    document.querySelectorAll('[data-progress-text]').forEach((t) => (t.textContent = `${done} / ${all.length} 页 · ${pct}%`));
    document.querySelectorAll('.ch-row[data-id]').forEach((r) => r.classList.toggle('done', isDone(r.dataset.id)));
  }
  Course.updateProgress = updateProgress;

  function buildToc(article, toc) {
    const heads = [...article.querySelectorAll('h2')].filter((h) => !h.closest('.chapter-end'));
    if (heads.length < 2) {
      toc.remove();
      return false;
    }
    toc.append(Course.el('b', { text: '本页目录' }));
    const links = heads.map((h, i) => {
      if (!h.id) h.id = 's' + (i + 1);
      const a = Course.el('a', { href: '#' + h.id, html: h.innerHTML.replace(/^\s*\d+\s*·\s*/, '') }); // 标题里可能有按语言切换的 span
      toc.append(a);
      return a;
    });
    const spy = () => {
      let cur = 0;
      heads.forEach((h, i) => {
        if (h.getBoundingClientRect().top < 120) cur = i;
      });
      links.forEach((a, i) => a.classList.toggle('on', i === cur));
    };
    addEventListener('scroll', spy, { passive: true });
    spy();
    return true;
  }

  // 阅读进度条；向下读时收起窄屏顶栏，往回滚再出现
  function trackScroll(bar) {
    let lastY = scrollY;
    const onScroll = () => {
      const y = scrollY;
      const max = document.documentElement.scrollHeight - innerHeight;
      bar.style.width = (max > 0 ? Math.min(100, (y / max) * 100) : 0) + '%';
      const body = document.body;
      if (body.classList.contains('nav-open') || body.classList.contains('toc-open')) return;
      // 方向判定按累计位移，慢慢滑也能触发
      if (y < 160) body.classList.remove('bar-hidden');
      if (y > lastY + 8) {
        if (y > 160) body.classList.add('bar-hidden');
        lastY = y;
      } else if (y < lastY - 8) {
        body.classList.remove('bar-hidden');
        lastY = y;
      }
    };
    addEventListener('scroll', onScroll, { passive: true });
    onScroll();
  }

  // ---------- 代码高亮（够用即可的单遍词法着色，不依赖外部库） ----------
  const KEYWORDS = {
    ts: 'const let var function return if else for while do break continue switch case default new class extends implements interface type enum import from export as async await try catch finally throw typeof instanceof in of void null undefined true false this super readonly public private protected static keyof yield',
    py: 'def return if elif else for while break continue import from as class try except finally raise with lambda None True False and or not in is async await pass yield global',
    bash: 'if then else fi for do done while case esac function export echo cd mkdir bun npm npx git gh curl',
    yaml: 'true false null',
    json: 'true false null',
    go: 'break case chan const continue default defer else fallthrough for func go goto if import interface map package range return select struct switch type var nil true false iota',
  };
  // 着色成类型的词：TS 按首字母大写，Go 用内建类型（Go 的大写标识符是导出名，不一定是类型）
  const GO_TYPES = new Set('any bool byte comparable error float32 float64 int int8 int16 int32 int64 rune string uint uint8 uint16 uint32 uint64 uintptr'.split(' '));
  const ALIAS = { golang: 'go', js: 'ts', javascript: 'ts', typescript: 'ts', tsx: 'ts', python: 'py', sh: 'bash', shell: 'bash', zsh: 'bash', yml: 'yaml' };

  function highlight(code, lang) {
    lang = ALIAS[lang] || lang;
    if (!KEYWORDS[lang]) return Course.escape(code);
    const kw = new Set(KEYWORDS[lang].split(' '));
    const hashComment = lang === 'py' || lang === 'bash' || lang === 'yaml';
    const re = hashComment
      ? /(#[^\n]*)|("""[\s\S]*?"""|"(?:\\.|[^"\\\n])*"|'(?:\\.|[^'\\\n])*')|\b(\d+(?:\.\d+)?)\b|([A-Za-z_][\w-]*)/g
      : /(\/\/[^\n]*|\/\*[\s\S]*?\*\/)|("(?:\\.|[^"\\\n])*"|'(?:\\.|[^'\\\n])*'|`(?:\\.|[^`\\])*`)|\b(\d+(?:\.\d+)?)\b|([A-Za-z_$][\w$]*)/g;
    let out = '';
    let last = 0;
    let m;
    while ((m = re.exec(code))) {
      out += Course.escape(code.slice(last, m.index));
      const [tok, com, str, num, word] = m;
      if (com) out += `<span class="tok-c">${Course.escape(com)}</span>`;
      else if (str) out += `<span class="tok-s">${Course.escape(str)}</span>`;
      else if (num) out += `<span class="tok-n">${num}</span>`;
      else if (word && kw.has(word)) out += `<span class="tok-k">${word}</span>`;
      else if (word && ((lang === 'ts' && /^[A-Z]/.test(word)) || (lang === 'go' && GO_TYPES.has(word)))) out += `<span class="tok-t">${word}</span>`;
      else out += Course.escape(tok);
      last = re.lastIndex;
    }
    return out + Course.escape(code.slice(last));
  }

  function setupCode() {
    document.querySelectorAll('pre > code').forEach((code) => {
      const cls = [...code.classList].find((c) => c.startsWith('lang-'));
      const raw = code.textContent.replace(/^\n/, '').replace(/\s+$/, '');
      if (cls) code.innerHTML = highlight(raw, cls.slice(5));
      else code.textContent = raw;
      const pre = code.parentElement;
      const btn = Course.el('button', { class: 'copy-btn', type: 'button', text: '复制' });
      btn.addEventListener('click', async () => {
        try {
          await navigator.clipboard.writeText(raw);
          btn.textContent = '已复制';
        } catch (_) {
          btn.textContent = '复制失败';
        }
        setTimeout(() => (btn.textContent = '复制'), 1500);
      });
      pre.append(btn);
    });
  }

  // ---------- TypeScript / Go 双版本 ----------
  // 全站一个选择，记在 html[data-code-lang]，CSS 按它隐藏另一种语言的内容：
  // - 课程自写的 lang-ts 代码块后面紧跟 lang-go 块时，自动合成一组并加切换按钮；
  // - 正文里与语言相关的说法、命令、文件路径写成 <span data-lang="ts">…</span><span data-lang="go">…</span>，
  //   整段或整块（含命令代码块）用 <div data-lang="…"> 包起来。
  // 切换入口：每组代码上方、页面标题下的总开关、侧边栏底部，三处同步。
  const LANGS = { ts: 'TypeScript', go: 'Go' };
  const langSwitch = () =>
    Course.el('div', { class: 'lang-switch', role: 'group', 'aria-label': '代码语言' },
      Object.entries(LANGS).map(([k, text]) => Course.el('button', { type: 'button', 'data-pick': k, text })));

  function setupCodeLangs() {
    const article = document.getElementById('content');
    document.querySelectorAll('pre > code.lang-ts').forEach((code) => {
      const pre = code.parentElement;
      const alt = pre.nextElementSibling;
      if (!alt || alt.tagName !== 'PRE' || !alt.querySelector(':scope > code.lang-go')) return;
      const group = Course.el('div', { class: 'code-langs' });
      pre.before(group);
      pre.dataset.lang = 'ts';
      alt.dataset.lang = 'go';
      group.append(langSwitch(), pre, alt);
    });
    // 有语言相关内容的页面，在标题下给一个显眼的总开关
    const meta = article && article.querySelector('.meta');
    if (meta && article.querySelector('[data-lang]')) {
      meta.after(Course.el('div', { class: 'lang-bar' }, [
        Course.el('b', { text: '代码语言' }),
        langSwitch(),
        Course.el('span', { text: '全站生效：代码、命令、文件路径和相关说明一起切换' }),
      ]));
    }
    const sideTools = document.querySelector('.sidebar-tools');
    if (sideTools) sideTools.prepend(langSwitch());

    const sync = () => {
      const lang = document.documentElement.dataset.codeLang === 'go' ? 'go' : 'ts';
      document.querySelectorAll('[data-pick]').forEach((b) => b.setAttribute('aria-pressed', String(b.dataset.pick === lang)));
    };
    // 切换会改变上方内容的高度：以被点的按钮（侧边栏里点的则以正文里第一个可见元素）为锚点，保持它在屏幕上不动
    const anchorFor = (btn) => {
      if (article && article.contains(btn)) return btn;
      return article && [...article.children].find((n) => n.getClientRects().length && n.getBoundingClientRect().bottom > 0);
    };
    document.addEventListener('click', (e) => {
      const btn = e.target.closest('[data-pick]');
      if (!btn || !LANGS[btn.dataset.pick]) return;
      const anchor = anchorFor(btn);
      const before = anchor && anchor.getBoundingClientRect().top;
      document.documentElement.dataset.codeLang = btn.dataset.pick;
      store.set('codeLang', btn.dataset.pick);
      sync();
      if (anchor) scrollBy({ top: anchor.getBoundingClientRect().top - before, behavior: 'instant' });
    });
    if (store.get('codeLang', 'ts') === 'go') document.documentElement.dataset.codeLang = 'go';
    sync();
  }

  // ---------- 表格横向滚动 ----------
  function wrapTables() {
    document.querySelectorAll('article table').forEach((t) => {
      if (t.parentElement.classList.contains('table-wrap')) return;
      const w = Course.el('div', { class: 'table-wrap' });
      t.replaceWith(w);
      w.append(t);
    });
  }

  // ---------- 分步动画 ----------
  // <figure class="anim"> 里放一个 SVG（元素用 data-k="键" 标记）和 <ol class="anim-steps">：
  //   <li data-show="a b" data-hide="c" data-hl="b">说明文字</li>
  // data-show 累积显示、data-hide 隐藏、data-hl 只在这一步高亮；从未出现在 data-show 里的 data-k 元素一直可见。
  // 也可以给 figure 加 data-dim：未高亮的已显示元素变淡，突出当前步骤。
  function setupAnims() {
    document.querySelectorAll('figure.anim').forEach((fig) => {
      const steps = [...fig.querySelectorAll('.anim-steps > li')];
      if (!steps.length) return;
      const words = (s) => (s || '').split(/\s+/).filter(Boolean);
      const managed = new Set(steps.flatMap((li) => words(li.dataset.show)));
      const nodes = [...fig.querySelectorAll('[data-k]')];
      const svgEl = fig.querySelector('svg'); // 全屏查看时会被搬走，按引用找它当前的滚动容器
      const caption = Course.el('div', { class: 'anim-caption', 'aria-live': 'polite' });
      const dots = Course.el('div', { class: 'anim-dots' });
      const prev = Course.el('button', { class: 'btn small', type: 'button', text: '← 上一步' });
      const next = Course.el('button', { class: 'btn small primary', type: 'button', text: '下一步 →' });
      const play = Course.el('button', { class: 'btn small', type: 'button', text: '▶ 自动播放' });
      const reset = Course.el('button', { class: 'btn small', type: 'button', text: '↺ 重来' });
      let i = 0;
      let timer = null;

      const render = () => {
        const visible = new Set();
        for (let s = 0; s <= i; s++) {
          words(steps[s].dataset.show).forEach((k) => visible.add(k));
          words(steps[s].dataset.hide).forEach((k) => visible.delete(k));
        }
        const hl = new Set(words(steps[i].dataset.hl));
        for (const n of nodes) {
          const keys = words(n.dataset.k);
          const shown = keys.some((k) => !managed.has(k) || visible.has(k));
          const lit = keys.some((k) => hl.has(k));
          n.classList.toggle('k-off', !shown);
          n.classList.toggle('hl', lit);
          n.classList.toggle('k-dim', fig.hasAttribute('data-dim') && shown && hl.size > 0 && !lit);
        }
        follow(svgEl && svgEl.parentElement, nodes.filter((n) => n.classList.contains('hl')));
        caption.innerHTML = `<b class="step-no">${i + 1}/${steps.length}</b>${steps[i].innerHTML}`;
        [...dots.children].forEach((d, j) => d.classList.toggle('on', j === i));
        prev.disabled = i === 0;
        next.disabled = i === steps.length - 1;
        fig.dispatchEvent(new CustomEvent('anim:step', { detail: { index: i, step: steps[i] } }));
      };
      const go = (n) => {
        i = Math.max(0, Math.min(steps.length - 1, n));
        render();
      };
      const stop = () => {
        clearInterval(timer);
        timer = null;
        play.textContent = '▶ 自动播放';
      };
      steps.forEach((_, j) => dots.append(Course.el('i', { title: `第 ${j + 1} 步`, onclick: () => (stop(), go(j)) })));
      prev.addEventListener('click', () => (stop(), go(i - 1)));
      next.addEventListener('click', () => (stop(), go(i + 1)));
      reset.addEventListener('click', () => (stop(), go(0)));
      play.addEventListener('click', () => {
        if (timer) return stop();
        if (i === steps.length - 1) go(0);
        play.textContent = '⏸ 暂停';
        timer = setInterval(() => {
          if (i >= steps.length - 1) return stop();
          go(i + 1);
        }, Number(fig.dataset.interval) || 2800);
      });
      const host = fig.querySelector('.diagram') || fig;
      host.after(caption, Course.el('div', { class: 'anim-bar' }, [prev, next, play, reset, dots]));
      fig.animGo = go;
      render();
      fig.classList.add('anim-init'); // 首帧状态就绪后再显示，避免加载时先闪出全部元素
    });
  }

  // 窄屏上图比容器宽时，把当前高亮的元素横向滚到可视区中间
  function follow(scroller, lit) {
    if (!scroller || !lit.length || scroller.scrollWidth <= scroller.clientWidth + 4) return;
    const box = scroller.getBoundingClientRect();
    const rects = lit.map((n) => n.getBoundingClientRect());
    const center = (Math.min(...rects.map((r) => r.left)) + Math.max(...rects.map((r) => r.right))) / 2;
    scroller.scrollTo({ left: scroller.scrollLeft + center - box.left - scroller.clientWidth / 2, behavior: 'smooth' });
  }

  // ---------- 看图 ----------
  // 点图或右上角按钮全屏查看：默认适应屏幕，可缩放（按钮、+/- 键、Ctrl/触控板滚轮、双指捏合、双击）和拖动平移。
  // 分步动画连同说明和控制条一起带进全屏，←/→ 切步骤。窄屏上图在正文里保持可读的最小宽度、横向滑动。
  // .widget 里的图本身可点击（选组件等），不接管点击，也不移出组件。
  function setupDiagrams() {
    let viewer = null;
    document.querySelectorAll('.diagram').forEach((d) => {
      if (!d.querySelector(':scope > svg')) return;
      const tools = Course.el('div', { class: 'diagram-tools' }, [Course.el('span', { text: '← 左右滑动看图 →' })]);
      if (!d.closest('.widget')) {
        const open = (e) => {
          e.stopPropagation();
          (viewer ||= createViewer()).open(d);
        };
        d.classList.add('zoomable');
        d.addEventListener('click', open);
        d.append(Course.el('button', { class: 'diagram-zoom', type: 'button', title: '全屏查看', 'aria-label': '全屏查看这张图', text: '⤢', onclick: open }));
        tools.append(Course.el('button', { class: 'btn small', type: 'button', text: '⤢ 全屏查看', onclick: open }));
      }
      d.after(tools);
    });
  }

  function createViewer() {
    const button = (text, label) => Course.el('button', { class: 'btn small', type: 'button', text, 'aria-label': label || text });
    const zoomOut = button('−', '缩小');
    const zoomIn = button('+', '放大');
    const fitBtn = button('适应屏幕');
    const closeBtn = button('✕ 关闭', '关闭全屏查看');
    const pct = Course.el('span', { class: 'lb-pct', 'aria-live': 'polite' });
    const title = Course.el('b', { class: 'lb-title' });
    const stage = Course.el('div', { class: 'lb-stage' });
    const foot = Course.el('div', { class: 'lb-foot' });
    const box = Course.el('div', { class: 'lightbox', role: 'dialog', 'aria-modal': 'true', 'aria-label': '全屏查看图示', hidden: '' }, [
      Course.el('div', { class: 'lb-head' }, [title, Course.el('div', { class: 'lb-zoom' }, [zoomOut, pct, zoomIn, fitBtn]), closeBtn]),
      stage,
      foot,
    ]);
    document.body.append(box);

    // 打开时把节点原样搬进来、关闭时放回占位处，分步动画的状态和事件监听都跟着走
    let src = null;
    let svg = null;
    let moved = [];
    let opener = null;
    let scrollY = 0;
    let w = 0;
    let h = 0;
    let scale = 1;
    let fitted = true;
    const fitScale = () => Math.min((stage.clientWidth - 32) / w, (stage.clientHeight - 32) / h);
    const limits = () => [Math.min(fitScale(), 1), Math.max(4, fitScale())];
    const apply = () => {
      svg.style.width = `${w * scale}px`;
      pct.textContent = `${Math.round(scale * 100)}%`;
      const [lo, hi] = limits();
      zoomOut.disabled = scale <= lo + 1e-3;
      zoomIn.disabled = scale >= hi - 1e-3;
      stage.classList.toggle('pannable', stage.scrollWidth > stage.clientWidth || stage.scrollHeight > stage.clientHeight);
    };
    const fit = () => {
      fitted = true;
      scale = fitScale();
      apply();
    };
    // 以 (cx, cy) 为锚点缩放：缩放前后这个点下面是图的同一位置
    const zoom = (next, cx, cy) => {
      const s = stage.getBoundingClientRect();
      cx ??= s.left + s.width / 2;
      cy ??= s.top + s.height / 2;
      const r = svg.getBoundingClientRect();
      const fx = (cx - r.left) / r.width;
      const fy = (cy - r.top) / r.height;
      const [lo, hi] = limits();
      scale = Math.min(hi, Math.max(lo, next));
      fitted = false;
      apply();
      const r2 = svg.getBoundingClientRect();
      stage.scrollLeft += r2.left + fx * r2.width - cx;
      stage.scrollTop += r2.top + fy * r2.height - cy;
    };

    const open = (d) => {
      src = d;
      svg = d.querySelector(':scope > svg');
      opener = document.activeElement;
      scrollY = window.scrollY;
      ({ width: w, height: h } = svg.viewBox.baseVal || {});
      if (!w || !h) ({ width: w, height: h } = svg.getBoundingClientRect());
      const fig = d.closest('figure');
      const anim = fig && fig.classList.contains('anim') ? fig : null;
      const cap = fig && fig.querySelector('figcaption');
      title.textContent = (cap && cap.textContent.trim()) || svg.getAttribute('aria-label') || '图示';
      d.style.minHeight = `${d.offsetHeight}px`; // 图搬走后正文不塌，关闭时页面不跳
      const nodes = [svg];
      if (anim) nodes.push(...anim.querySelectorAll(':scope > .anim-caption, :scope > .anim-bar'));
      moved = nodes.map((n) => {
        const mark = document.createComment('');
        n.before(mark);
        return [mark, n];
      });
      stage.append(svg);
      foot.append(...nodes.slice(1));
      box.classList.toggle('anim', !!anim);
      box.classList.toggle('anim-init', !!anim);
      box.hidden = false;
      document.body.classList.add('lb-open');
      fit();
      closeBtn.focus();
    };
    const close = () => {
      if (box.hidden) return;
      svg.style.width = '';
      for (const [mark, n] of moved) mark.replaceWith(n);
      moved = [];
      src.style.minHeight = '';
      box.hidden = true;
      document.body.classList.remove('lb-open');
      window.scrollTo({ top: scrollY, behavior: 'instant' });
      closeBtn.blur();
      if (opener && opener !== document.body && opener.focus) opener.focus({ preventScroll: true });
    };

    zoomOut.addEventListener('click', () => zoom(scale / 1.25));
    zoomIn.addEventListener('click', () => zoom(scale * 1.25));
    fitBtn.addEventListener('click', fit);
    closeBtn.addEventListener('click', close);
    addEventListener('resize', () => !box.hidden && fitted && fit());

    document.addEventListener('keydown', (e) => {
      if (box.hidden) return;
      const bar = foot.querySelectorAll('.anim-bar > button');
      if (e.key === 'Escape') close();
      else if (e.key === '+' || e.key === '=') zoom(scale * 1.25);
      else if (e.key === '-') zoom(scale / 1.25);
      else if (e.key === '0') fit();
      else if (e.key === 'ArrowLeft' && bar.length) bar[0].click();
      else if (e.key === 'ArrowRight' && bar.length) bar[1].click();
      else if (e.key === 'Tab') {
        // 焦点留在全屏层里
        const items = [...box.querySelectorAll('button:not([disabled]), a[href], [tabindex]:not([tabindex="-1"])')];
        const i = items.indexOf(document.activeElement);
        if (e.shiftKey ? i <= 0 : i === items.length - 1) {
          e.preventDefault();
          items[e.shiftKey ? items.length - 1 : 0].focus();
        }
        return;
      } else return;
      e.preventDefault();
    });

    stage.addEventListener('wheel', (e) => {
      if (!e.ctrlKey && !e.metaKey) return; // 普通滚轮照常滚动；触控板捏合会带 ctrlKey
      e.preventDefault();
      zoom(scale * Math.exp(-e.deltaY * 0.01), e.clientX, e.clientY);
    }, { passive: false });
    stage.addEventListener('dblclick', (e) => (fitted ? zoom(Math.max(1, fitScale() * 2), e.clientX, e.clientY) : fit()));

    // 双指捏合：单指平移交给浏览器原生滚动（touch-action: pan-x pan-y）
    let pinch = null;
    const span = (t) => Math.hypot(t[0].clientX - t[1].clientX, t[0].clientY - t[1].clientY);
    stage.addEventListener('touchstart', (e) => {
      if (e.touches.length === 2) pinch = { d: span(e.touches), s: scale };
    }, { passive: true });
    stage.addEventListener('touchmove', (e) => {
      if (!pinch || e.touches.length !== 2) return;
      e.preventDefault();
      const [a, b] = e.touches;
      zoom(pinch.s * (span(e.touches) / pinch.d), (a.clientX + b.clientX) / 2, (a.clientY + b.clientY) / 2);
    }, { passive: false });
    stage.addEventListener('touchend', (e) => e.touches.length < 2 && (pinch = null));

    // 鼠标拖动平移；移动超过几像素才算拖动，拖完不触发"点空白处关闭"
    let drag = null;
    let dragged = false;
    stage.addEventListener('pointerdown', (e) => {
      if (e.pointerType !== 'mouse' || e.button !== 0) return;
      drag = { id: e.pointerId, x: e.clientX, y: e.clientY, l: stage.scrollLeft, t: stage.scrollTop, moving: false };
      dragged = false;
    });
    stage.addEventListener('pointermove', (e) => {
      if (!drag) return;
      const dx = e.clientX - drag.x;
      const dy = e.clientY - drag.y;
      if (!drag.moving && Math.hypot(dx, dy) > 4) {
        drag.moving = true;
        stage.setPointerCapture(drag.id);
        stage.classList.add('dragging');
      }
      if (drag.moving) {
        stage.scrollLeft = drag.l - dx;
        stage.scrollTop = drag.t - dy;
      }
    });
    const endDrag = () => {
      if (!drag) return;
      dragged = drag.moving;
      drag = null;
      stage.classList.remove('dragging');
    };
    stage.addEventListener('pointerup', endDrag);
    stage.addEventListener('pointercancel', endDrag);
    stage.addEventListener('click', (e) => e.target === stage && !dragged && close());

    return { open };
  }

  // ---------- 选项卡 ----------
  // <div class="tabs"><div class="tab-panel" data-label="标题">…</div>…</div>
  function setupTabs() {
    document.querySelectorAll('.tabs').forEach((tabs) => {
      const panels = [...tabs.querySelectorAll(':scope > .tab-panel')];
      const btns = Course.el('div', { class: 'tab-btns', role: 'tablist' });
      panels.forEach((p, j) => {
        const b = Course.el('button', { type: 'button', role: 'tab', text: p.dataset.label || `选项 ${j + 1}` });
        b.addEventListener('click', () => {
          panels.forEach((x, k) => x.classList.toggle('on', k === j));
          [...btns.children].forEach((x, k) => x.classList.toggle('on', k === j));
        });
        btns.append(b);
      });
      tabs.prepend(btns);
      if (panels.length) btns.children[0].click();
    });
  }

  // ---------- 小测 ----------
  // <div class="quiz" data-answer="2"><p class="q">…</p><ol><li>…</li></ol><div class="explain">…</div></div>（答案从 1 开始数）
  function setupQuizzes() {
    document.querySelectorAll('.quiz').forEach((quiz) => {
      const answer = Number(quiz.dataset.answer) - 1;
      const options = [...quiz.querySelectorAll('ol > li')];
      options.forEach((li, j) => {
        li.tabIndex = 0;
        const pick = () => {
          if (quiz.classList.contains('answered')) return;
          quiz.classList.add('answered');
          li.classList.add(j === answer ? 'right' : 'wrong');
          options[answer].classList.add('right');
        };
        li.addEventListener('click', pick);
        li.addEventListener('keydown', (e) => (e.key === 'Enter' || e.key === ' ') && (e.preventDefault(), pick()));
      });
      const redo = Course.el('button', { class: 'btn small', type: 'button', text: '重做', style: 'margin-top:10px' });
      redo.addEventListener('click', () => {
        quiz.classList.remove('answered');
        options.forEach((o) => o.classList.remove('right', 'wrong'));
      });
      const explain = quiz.querySelector('.explain');
      if (explain) explain.append(Course.el('div', {}, [redo]));
    });
  }

  // ---------- 勾选清单（按页面 + 序号保存） ----------
  function setupChecklists() {
    const page = document.body.dataset.page || 'x';
    document.querySelectorAll('ul.checklist').forEach((ul, u) => {
      [...ul.children].forEach((li, j) => {
        const key = `check:${page}:${ul.dataset.key || u}:${j}`;
        const box = Course.el('input', { type: 'checkbox', 'aria-label': '完成' });
        const span = Course.el('span');
        while (li.firstChild) span.append(li.firstChild);
        li.append(box, span);
        box.checked = store.get(key, false);
        li.classList.toggle('checked', box.checked);
        box.addEventListener('change', () => {
          store.set(key, box.checked);
          li.classList.toggle('checked', box.checked);
        });
      });
    });
  }

  // ---------- 箭头标记（所有内联 SVG 共用 url(#arr) 等） ----------
  function injectMarkers() {
    const ns = 'http://www.w3.org/2000/svg';
    const svg = document.createElementNS(ns, 'svg');
    svg.setAttribute('class', 'sr-only');
    svg.setAttribute('aria-hidden', 'true');
    const colors = { arr: 'var(--muted)', 'arr-a': 'var(--accent)', 'arr-b': 'var(--accent-2)', 'arr-g': 'var(--ok)', 'arr-r': 'var(--danger)' };
    const defs = document.createElementNS(ns, 'defs');
    for (const [id, color] of Object.entries(colors)) {
      const m = document.createElementNS(ns, 'marker');
      m.setAttribute('id', id);
      m.setAttribute('viewBox', '0 0 10 10');
      m.setAttribute('refX', '9');
      m.setAttribute('refY', '5');
      m.setAttribute('markerWidth', '7');
      m.setAttribute('markerHeight', '7');
      m.setAttribute('orient', 'auto-start-reverse');
      const p = document.createElementNS(ns, 'path');
      p.setAttribute('d', 'M0,0 L10,5 L0,10 z');
      p.setAttribute('style', `fill:${color}`);
      m.append(p);
      defs.append(m);
    }
    svg.append(defs);
    document.body.prepend(svg);
  }

  function init() {
    injectMarkers();
    buildLayout();
    wrapTables();
    setupCode();
    setupCodeLangs();
    setupAnims();
    setupDiagrams();
    setupTabs();
    setupQuizzes();
    setupChecklists();
    isReady = true;
    readyQueue.splice(0).forEach((fn) => fn());
  }

  if (document.readyState === 'loading') document.addEventListener('DOMContentLoaded', init);
  else init();
})();
