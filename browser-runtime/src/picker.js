import { randomBytes } from 'node:crypto';

// Installed before site scripts. Internal node identities live in a WeakMap;
// picking never adds attributes/styles or dispatches page input events.
function installProbe({ key }) {
  const invoke = Function.prototype.call.bind(Function.prototype.call);
  const method = (proto, name) => { const fn = proto[name]; return (receiver, ...args) => invoke(fn, receiver, ...args); };
  const getter = (proto, name) => { const fn = Object.getOwnPropertyDescriptor(proto, name).get; return receiver => invoke(fn, receiver); };
  const getAttribute = method(Element.prototype, 'getAttribute');
  const getBox = method(Element.prototype, 'getBoundingClientRect');
  const clientLeft = getter(Element.prototype, 'clientLeft'), clientTop = getter(Element.prototype, 'clientTop');
  const clientWidth = getter(Element.prototype, 'clientWidth'), clientHeight = getter(Element.prototype, 'clientHeight');
  const getRoot = method(Node.prototype, 'getRootNode');
  const getAnimations = method(Element.prototype, 'getAnimations');
  const parseCSSNumber = Number.parseFloat;
  const pageAnimations = Document.prototype.getAnimations.bind(document);
  const keyframes = method(KeyframeEffect.prototype, 'getKeyframes');
  const animationState = getter(Animation.prototype, 'playState');
  const animationEffect = getter(Animation.prototype, 'effect');
  const effectTarget = getter(KeyframeEffect.prototype, 'target');
  const effectPseudo = getter(KeyframeEffect.prototype, 'pseudoElement');
  const elementFromPoint = method(Document.prototype, 'elementFromPoint');
  const shadowElementFromPoint = method(ShadowRoot.prototype, 'elementFromPoint');
  const byId = Document.prototype.getElementById.bind(document);
  const createRange = Document.prototype.createRange.bind(document);
  const createWalker = Document.prototype.createTreeWalker.bind(document);
  const nextNode = method(TreeWalker.prototype, 'nextNode');
  const rangeSelect = method(Range.prototype, 'selectNodeContents');
  const rangeBoxes = method(Range.prototype, 'getClientRects');
  const computedStyle = getComputedStyle.bind(globalThis);
  const styleProperty = method(CSSStyleDeclaration.prototype, 'getPropertyValue');
  const parentElement = getter(Node.prototype, 'parentElement');
  const childNodes = getter(Node.prototype, 'childNodes');
  const textContent = getter(Node.prototype, 'textContent');
  const children = getter(Element.prototype, 'children');
  const shadowRoot = getter(Element.prototype, 'shadowRoot');
  const rootHost = getter(ShadowRoot.prototype, 'host');
  const tagOf = getter(Element.prototype, 'tagName');
  const editable = getter(HTMLElement.prototype, 'isContentEditable');
  const detailsOpen = getter(HTMLDetailsElement.prototype, 'open');
  const Observer = MutationObserver, observe = method(MutationObserver.prototype, 'observe');
  const disconnect = method(MutationObserver.prototype, 'disconnect'), takeRecords = method(MutationObserver.prototype, 'takeRecords');
  const labelsGetters = new Map([
    ['INPUT', getter(HTMLInputElement.prototype, 'labels')], ['TEXTAREA', getter(HTMLTextAreaElement.prototype, 'labels')],
    ['SELECT', getter(HTMLSelectElement.prototype, 'labels')], ['BUTTON', getter(HTMLButtonElement.prototype, 'labels')],
  ]);
  // Frame sampling (startSampling below) uses only these natives.
  const clock = performance.now.bind(performance);
  const SizeWatch = ResizeObserver, sizeObserve = method(ResizeObserver.prototype, 'observe'), sizeDisconnect = method(ResizeObserver.prototype, 'disconnect');
  const frameRequest = globalThis.requestAnimationFrame, timerRequest = globalThis.setTimeout, settled = Promise.prototype.then;
  const taskScheduler = globalThis.scheduler, schedulerPost = taskScheduler && typeof globalThis.Scheduler?.prototype?.postTask === 'function' ? method(globalThis.Scheduler.prototype, 'postTask') : null;
  const styleOf = el => {
    const css = computedStyle(el);
    const out = {};
    for (const name of ['display', 'visibility', 'opacity', 'content-visibility', 'clip-path', 'clip', 'overflow-x', 'overflow-y', 'transform', 'perspective', 'translate', 'rotate', 'scale', 'zoom', 'padding-left', 'padding-top', 'padding-right', 'padding-bottom']) out[name] = styleProperty(css, name);
    return out;
  };
  const identities = new WeakMap();
  // Every document (including same-origin frames and later navigations) gets
  // its own namespace. A local node sequence alone can alias another frame's
  // first node when reconciling a preview with a coordinate hit.
  const documentPrefix = Array.from(crypto.getRandomValues(new Uint8Array(12)), byte => byte.toString(16).padStart(2, '0')).join('');
  let next = 0;
  const identityOf = el => {
    if (!identities.has(el)) identities.set(el, `${documentPrefix}:${++next}`);
    return identities.get(el);
  };
  const attr = getAttribute;
  const parent = el => { const direct = parentElement(el); if (direct) return direct; const root = getRoot(el); return root instanceof ShadowRoot ? rootHost(root) : null; };
  const boxOf = getBox;
  const tidy = (value, limit) => String(value ?? '').replace(/\s+/g, ' ').trim().slice(0, limit);
  const closedDetails = node => {
    for (let current = node; current; current = parent(current)) {
      const container = parent(current);
      if (container && tagOf(container) === 'DETAILS' && !detailsOpen(container)) {
        const summary = Array.from(children(container)).find(child => tagOf(child) === 'SUMMARY');
        if (current !== summary) return true;
      }
    }
    return false;
  };
  const hidden = el => {
    if (closedDetails(el)) return true;
    for (let node = el; node; node = parent(node)) {
      const style = styleOf(node);
      if (attr(node, 'hidden') !== null || attr(node, 'aria-hidden') === 'true' || style.display === 'none' || style.visibility !== 'visible' || style['content-visibility'] === 'hidden' || Number(style.opacity) === 0) return true;
    }
    return false;
  };
  const field = el => ['INPUT', 'TEXTAREA', 'SELECT', 'OPTION'].includes(tagOf(el)) || (el instanceof HTMLElement && editable(el));
  const visibleText = (el, limit) => {
    if (field(el) || hidden(el)) return '';
    let text = '', count = 0;
    const visit = node => {
      if (++count > 1200 || text.length >= limit) return;
      if (node.nodeType === Node.TEXT_NODE) {
        // Text in closed details is present in the DOM but not rendered. Range
        // rects also preserve visible descendants of display:contents parents.
        if (closedDetails(node)) return;
        const range = createRange();
        rangeSelect(range, node);
        let left = 0, top = 0, right = innerWidth, bottom = innerHeight;
        for (let ancestor = parentElement(node); ancestor; ancestor = parent(ancestor)) {
          const style = styleOf(ancestor), box = boxOf(ancestor);
          if (style['clip-path'] !== 'none' || style.clip !== 'auto') return;
          if (['hidden', 'clip', 'scroll', 'auto'].includes(style['overflow-x'])) { left = Math.max(left, box.left); right = Math.min(right, box.right); }
          if (['hidden', 'clip', 'scroll', 'auto'].includes(style['overflow-y'])) { top = Math.max(top, box.top); bottom = Math.min(bottom, box.bottom); }
        }
        const boxes = Array.from(rangeBoxes(range)).filter(r => r.width > 0 && r.height > 0);
        if (boxes.length && boxes.every(r => r.left >= left - .5 && r.right <= right + .5 && r.top >= top - .5 && r.bottom <= bottom + .5)) text += ` ${textContent(node) ?? ''}`;
        return;
      }
      if (node.nodeType !== Node.ELEMENT_NODE || ['SCRIPT', 'STYLE', 'NOSCRIPT', 'TEMPLATE', 'IFRAME', 'FRAME'].includes(tagOf(node)) || field(node) || hidden(node)) return;
      for (const child of childNodes(node)) {
        if (count >= 1200 || text.length >= limit) break;
        visit(child);
      }
    };
    visit(el);
    return tidy(text, limit);
  };

  // Hit-relevant animation classes, cached per effect (setKeyframes clears).
  // "paint" cannot change layout or hit-testing (colour, opacity, shadows).
  // "self" moves or re-stacks only the animated subtree (transforms, insets,
  // clip-path, visibility...). Anything else ("layout": sizes, margins,
  // fonts...) may move any other element of the document.
  const metaKeys = new Set(['offset', 'computedOffset', 'easing', 'composite']);
  const paintKey = /^(opacity|color|background.*|border.*Color|outline.*|boxShadow|textShadow|filter|backdropFilter|fill|fillOpacity|stroke|strokeOpacity|strokeDash.*|stopColor|stopOpacity|floodColor|floodOpacity|lightingColor|caretColor|accentColor|textDecorationColor|columnRuleColor|mixBlendMode|maskPosition|maskSize)$/;
  const selfKey = /^(transform|translate|rotate|scale|transformOrigin|transformBox|perspective|perspectiveOrigin|offset[A-Z].*|top|left|right|bottom|inset.*|visibility|pointerEvents|clipPath|zIndex|strokeWidth|d|cx|cy|r|rx|ry|x|y)$/;
  const effectKinds = new WeakMap();
  const setKeyframes = KeyframeEffect.prototype.setKeyframes;
  try {
    Object.defineProperty(KeyframeEffect.prototype, 'setKeyframes', { configurable: true, writable: true, value: function (...args) {
      const result = Reflect.apply(setKeyframes, this, args); effectKinds.delete(this); return result;
    } });
  } catch { /* The cache is then only filled for effects created before. */ }
  const propertyKind = effect => {
    if (effectKinds.has(effect)) return effectKinds.get(effect);
    let kind = 'paint';
    for (const frame of keyframes(effect)) for (const name of Object.keys(frame)) {
      if (metaKeys.has(name) || paintKey.test(name)) continue;
      if (selfKey.test(name)) { if (kind === 'paint') kind = 'self'; continue; }
      kind = 'layout';
    }
    effectKinds.set(effect, kind);
    return kind;
  };
  const objectIds = new WeakMap();
  let nextObject = 0;
  const objectId = value => { if (!objectIds.has(value)) objectIds.set(value, `${documentPrefix}:a${++nextObject}`); return objectIds.get(value); };
  // Where a moving or changing subtree can paint or be hit is an extent
  // { r, c }: r is the union of its border boxes (null over budget) and c an
  // overflow clip that provably bounds all of it (null when none does).
  const clipStyle = el => {
    const css = computedStyle(el), value = name => styleProperty(css, name);
    return { display: value('display'), position: value('position'), ox: value('overflow-x'), oy: value('overflow-y'), contain: value('contain'),
      block: value('transform') !== 'none' || value('perspective') !== 'none' || value('filter') !== 'none' || /paint|layout|strict|content/.test(value('contain')) || /transform|perspective|filter/.test(value('will-change')) };
  };
  const clipBoxes = new Set(['block', 'flow-root', 'inline-block', 'flex', 'inline-flex', 'grid', 'inline-grid', 'list-item']);
  const clipAxis = (clip, start, end, axis) => {
    const c = clip ?? { x: -1e6, y: -1e6, width: 2e6, height: 2e6 };
    if (axis === 'x') { const x = Math.max(c.x, start), right = Math.min(c.x + c.width, end); return { ...c, x, width: Math.max(0, right - x) }; }
    const y = Math.max(c.y, start), bottom = Math.min(c.y + c.height, end); return { ...c, y, height: Math.max(0, bottom - y) };
  };
  // Only an element that is the containing block of all of its positioned
  // descendants (transform, filter, contain...) keeps its whole subtree inside
  // the overflow clips of its own containing-block chain. html/body overflow
  // belongs to the viewport and is never used.
  const clipOf = el => {
    const own = clipStyle(el);
    if (!own.block) return null;
    return clipChain(parent(el), own.position);
  };
  // Clips of the containing-block chain of a box positioned `position`,
  // starting at its parent box `from`.
  const clipChain = (from, position) => {
    let mode = position === 'fixed' ? 'fixed' : position === 'absolute' ? 'absolute' : 'flow', clip = null;
    for (let node = from; node && !['HTML', 'BODY'].includes(tagOf(node)); node = parent(node)) {
      const style = clipStyle(node);
      if (mode === 'absolute' && style.position === 'static' && !style.block) continue;
      if (mode === 'fixed' && !style.block) continue;
      const box = boxOf(node), paint = /paint|strict|content/.test(style.contain), applies = clipBoxes.has(style.display);
      if (paint || applies && style.ox !== 'visible') clip = clipAxis(clip, box.left, box.right, 'x');
      if (paint || applies && style.oy !== 'visible') clip = clipAxis(clip, box.top, box.bottom, 'y');
      mode = style.position === 'fixed' ? 'fixed' : style.position === 'absolute' ? 'absolute' : 'flow';
    }
    return clip;
  };
  const extentOf = (el, budget) => {
    const r = subtreeExtent(el, budget), c = clipOf(el);
    return r || c ? { r, c } : null;
  };
  // A pseudo-element's box cannot be measured from script, but it is a child
  // box of its element: the overflow clips on its own containing-block chain
  // (from that element up) still bound it. Unbounded without such a clip.
  const pseudoExtent = (el, pseudo) => {
    const c = clipChain(el, styleProperty(computedStyle(el, pseudo), 'position'));
    return c ? { r: null, c } : null;
  };
  // Union of the border boxes of an element and its descendants (open shadow
  // trees included) under a shared element budget. null means unbounded.
  const subtreeExtent = (el, budget) => {
    let left = Infinity, top = Infinity, right = -Infinity, bottom = -Infinity;
    const add = node => {
      const box = boxOf(node);
      if (box.width <= 0 && box.height <= 0) return;
      left = Math.min(left, box.left); top = Math.min(top, box.top); right = Math.max(right, box.right); bottom = Math.max(bottom, box.bottom);
    };
    const roots = [el];
    add(el);
    while (roots.length) {
      const root = roots.pop(), open = root.nodeType === 1 ? shadowRoot(root) : null;
      if (open) roots.push(open);
      const walker = createWalker(root, NodeFilter.SHOW_ELEMENT);
      for (let node; (node = nextNode(walker));) {
        if (--budget.left < 0) return null;
        add(node);
        const nested = shadowRoot(node);
        if (nested) roots.push(nested);
      }
    }
    return right > left || bottom > top ? { x: left, y: top, width: right - left, height: bottom - top } : { x: 0, y: 0, width: 0, height: 0 };
  };
  const plainBox = el => { const box = boxOf(el); return { x: box.left, y: box.top, width: box.width, height: box.height }; };
  // An <svg> region: its content stays inside its box only while its own
  // overflow clips (the default); otherwise use where the content is.
  const svgExtent = (svg, budget) => {
    const css = computedStyle(svg);
    const clips = styleProperty(css, 'overflow-x') !== 'visible' && styleProperty(css, 'overflow-y') !== 'visible';
    return clips ? { r: plainBox(svg), c: null } : extentOf(svg, budget);
  };
  const animationFacts = (animation, budget) => {
    const effect = animationEffect(animation);
    if (!(effect instanceof KeyframeEffect)) return null;
    let kind = propertyKind(effect);
    if (kind === 'paint') return null;
    const target = effectTarget(effect);
    if (kind === 'layout' && target && ['absolute', 'fixed'].includes(styleProperty(computedStyle(target), 'position'))) kind = 'self';
    const pseudo = effectPseudo(effect);
    const ext = kind !== 'self' || !target ? null : pseudo ? pseudoExtent(target, pseudo) : extentOf(target, budget);
    return { id: objectId(animation), kind, ext, target };
  };
  // Is node an ancestor-or-self of el across shadow boundaries?
  const encloses = (node, el) => { for (let current = el; current; current = parent(current)) if (current === node) return true; return false; };
  // Identical to region() on the worker side (below the probe): where an
  // extent observed at two instants may have been in between.
  const region = (a, b) => {
    if (!a || !b) return null;
    let motion = null;
    if (a.r && b.r) {
      const x = Math.min(a.r.x, b.r.x), y = Math.min(a.r.y, b.r.y);
      const width = Math.max(a.r.x + a.r.width, b.r.x + b.r.width) - x, height = Math.max(a.r.y + a.r.height, b.r.y + b.r.height) - y;
      const margin = 2 + Math.min(48, 0.15 * Math.max(width, height));
      motion = { x: x - margin, y: y - margin, width: width + 2 * margin, height: height + 2 * margin };
    }
    let bound = null;
    if (a.c && b.c) { const x = Math.min(a.c.x, b.c.x), y = Math.min(a.c.y, b.c.y); bound = { x, y, width: Math.max(a.c.x + a.c.width, b.c.x + b.c.width) - x, height: Math.max(a.c.y + a.c.height, b.c.y + b.c.height) - y }; }
    if (motion && bound) {
      const x = Math.max(motion.x, bound.x), y = Math.max(motion.y, bound.y), right = Math.min(motion.x + motion.width, bound.x + bound.width), bottom = Math.min(motion.y + motion.height, bound.y + bound.height);
      return right > x && bottom > y ? { x, y, width: right - x, height: bottom - y } : { x: -1e6, y: -1e6, width: 0, height: 0 };
    }
    return motion ?? bound;
  };
  const covers = (rect, x, y) => x >= rect.x && y >= rect.y && x <= rect.x + rect.width && y <= rect.y + rect.height;

  // Selection-time watches: a MutationObserver on the element's own subtree
  // (attributes included). Its records prove whether the element's content
  // changed after a screenshot was certified, without a page-wide revision.
  const watches = new Map();
  let nextWatch = 0;
  // Text, structure and every attribute count, except an inline style edit
  // that only moves its subtree (transforms): it cannot change what the
  // element says, and its movement is judged by position instead.
  const moveOnly = /^(transform|translate|rotate|scale|transform-origin|will-change|transition(-[a-z]+)*)$/;
  const styleNames = text => {
    const out = new Map(), source = String(text ?? '');
    let depth = 0, quote = '', start = 0;
    for (let index = 0; index <= source.length; index++) {
      const char = source[index];
      if (quote) { if (char === '\\') index++; else if (char === quote) quote = ''; continue; }
      if (char === '"' || char === "'") quote = char;
      else if (char === '(') depth++;
      else if (char === ')') depth = Math.max(0, depth - 1);
      else if (index === source.length || char === ';' && !depth) {
        const part = source.slice(start, index), colon = part.indexOf(':');
        if (colon > 0) out.set(part.slice(0, colon).trim().toLowerCase(), part.slice(colon + 1).trim());
        start = index + 1;
      }
    }
    return out;
  };
  const movesOnly = record => {
    if (record.type !== 'attributes' || record.attributeName !== 'style') return false;
    const before = styleNames(record.oldValue), after = styleNames(attr(record.target, 'style'));
    for (const [name, value] of before) if (after.get(name) !== value && !moveOnly.test(name)) return false;
    for (const [name, value] of after) if (before.get(name) !== value && !moveOnly.test(name)) return false;
    return true;
  };
  const watch = el => {
    const id = `w${++nextWatch}`, entry = { el, dirty: false, observer: null };
    entry.observer = new Observer(records => { if (records.some(record => !movesOnly(record))) { entry.dirty = true; disconnect(entry.observer); } });
    observe(entry.observer, el, { subtree: true, attributes: true, attributeOldValue: true, childList: true, characterData: true });
    watches.set(id, entry);
    while (watches.size > 32) { const [oldest, value] = watches.entries().next().value; disconnect(value.observer); watches.delete(oldest); }
    return id;
  };
  const watchClean = (id, el) => {
    const entry = watches.get(id);
    if (!entry || entry.el !== el) return false;
    if (!entry.dirty && takeRecords(entry.observer).some(record => !movesOnly(record))) { entry.dirty = true; disconnect(entry.observer); }
    return !entry.dirty;
  };

  const inspect = (el, pageWide = true) => {
    const box = boxOf(el);
    if (hidden(el) || box.width <= 0 || box.height <= 0) return null;
    // A moving sibling can uncover a stationary target without a DOM write.
    // The strict legacy path rejects running layout/transform animations on
    // the whole page; preview/commit bound them by position instead.
    let transformed = false, animated = pageWide && pageAnimations().some(animation => animationState(animation) === 'running' && animation.effect instanceof KeyframeEffect && propertyKind(animation.effect) !== 'paint');
    let padding;
    for (let node = el; node; node = parent(node)) {
      const style = styleOf(node);
      if (node === el) padding = ['left', 'top', 'right', 'bottom'].map(side => parseCSSNumber(style[`padding-${side}`]));
      transformed ||= style.transform !== 'none' || style.perspective !== 'none' ||
        !['none', ''].includes(style.translate) || !['none', ''].includes(style.rotate) || !['none', ''].includes(style.scale) ||
        (style.zoom !== 'normal' && style.zoom !== '' && Number(style.zoom) !== 1);
      // Preview/commit accept colour or opacity animation on the element:
      // it repaints in place. Anything that can move it is refused.
      // (Element.getAnimations() includes the element's pseudo-elements; those
      // do not move the element, and are bounded like any other animation.)
      animated ||= getAnimations(node).some(animation => {
        if (animationState(animation) !== 'running') return false;
        if (pageWide) return true;
        const effect = animationEffect(animation);
        return !(effect instanceof KeyframeEffect) || !effectPseudo(effect) && propertyKind(effect) !== 'paint';
      });
    }
    const tag = tagOf(el).toLowerCase();
    const frame = ['iframe', 'frame'].includes(tag), validPadding = padding.every(value => Number.isFinite(value) && value >= 0);
    if (frame && !validPadding) transformed = true; // An uncertain content origin stays on the frame container.
    const [left, top, right, bottom] = frame && validPadding ? padding : [0, 0, 0, 0];
    return { tag, animated, transformed, left: box.left + clientLeft(el) + left, top: box.top + clientTop(el) + top,
      width: Math.max(0, clientWidth(el) - left - right), height: Math.max(0, clientHeight(el) - top - bottom) };
  };
  const roleOf = el => {
    const tag = tagOf(el).toLowerCase();
    const inputType = attr(el, 'type');
    const inputRole = ['checkbox', 'radio'].includes(inputType) ? inputType : ['button', 'submit', 'reset'].includes(inputType) ? 'button' : 'textbox';
    return tidy(attr(el, 'role') || ({ a: 'link', button: 'button', input: inputRole, textarea: 'textbox', select: 'combobox', img: 'img' }[tag] || tag), 80);
  };
  const geometry = el => { const box = boxOf(el); return { x: box.left, y: box.top, width: box.width, height: box.height }; };
  const summarize = el => {
    const tag = tagOf(el).toLowerCase(), role = roleOf(el);
    const labelled = (attr(el, 'aria-labelledby') || '').split(/\s+/).slice(0, 8).map(id => {
      const label = byId(id);
      return label ? visibleText(label, 300) : '';
    }).join(' ');
    const label = Array.from(labelsGetters.get(tagOf(el))?.(el) ?? []).slice(0, 8).map(label => visibleText(label, 300)).join(' ');
    const text = visibleText(el, 800);
    const name = tidy(attr(el, 'aria-label') || labelled || label || attr(el, 'alt') || attr(el, 'title') || attr(el, 'placeholder') || text, 300);
    return { identity: identityOf(el), tag: tag.slice(0, 32), role, name, text };
  };
  const hit = (x, y) => {
    let el = elementFromPoint(document, x, y);
    for (let depth = 0; el && shadowRoot(el) && depth < 12; depth++) {
      const deeper = shadowElementFromPoint(shadowRoot(el), x, y);
      if (!deeper || deeper === el) break;
      el = deeper;
    }
    return el && !['HTML', 'BODY'].includes(tagOf(el)) ? el : null;
  };
  // What the worker compares between observations (witnessOf there): scroll,
  // viewport, and the hit element with its box and content box.
  const witnessOf = (doc, el, facts) => JSON.stringify([doc, scrollX, scrollY, innerWidth, innerHeight,
    el && facts ? [identityOf(el), facts.tag.slice(0, 32), plainBox(el), facts.transformed, facts.left, facts.top, facts.width, facts.height] : null]);

  // Frame sampling around a capture. The screenshot shows a frame rendered
  // between the two observations that bracket it, so observing the point in
  // every such frame proves what the screenshot shows there, however busy the
  // rest of the document is. Each frame is observed in its ResizeObserver
  // phase (after layout and every animation frame callback, before paint);
  // a page write after that observation and before the frame's first task (a
  // user-blocking task posted from the observation) makes the frame "late",
  // since its pixels may then differ from what was observed. Nothing here
  // writes to the page: the observer is private and only re-observes.
  let sampler = null, samplers = 0;
  const post = task => {
    const run = () => { try { task(); } catch { /* never surfaces in the page */ } };
    try { if (schedulerPost) { invoke(settled, schedulerPost(taskScheduler, run, { priority: 'user-blocking' }), undefined, () => {}); return; } } catch { /* fall back */ }
    invoke(timerRequest, globalThis, run, 0);
  };
  const stopSampling = s => {
    if (!s || s.stopped) return;
    s.stopped = true;
    if (sampler === s) sampler = null;
    try { sizeDisconnect(s.watcher); } catch { /* gone */ }
  };
  const startSampling = (x, y, rev, witness, target) => {
    stopSampling(sampler);
    // frames: frames observed; missed: animation frames whose observer phase
    // reported nothing (the observed element had no box then); mismatch:
    // frames that observed something else at the point; late: frames written
    // to after their observation.
    const s = { id: `s${++samplers}`, frames: 0, missed: 0, mismatch: 0, late: 0, open: null, expect: false, stopped: false, started: clock(), watcher: null };
    const sequence = () => { rev.fast(); return rev.seq(); };
    s.settle = frame => { if (frame.done) return; frame.done = true; if (sequence() !== frame.seq) s.late++; };
    s.watcher = new SizeWatch(() => {
      if (s.stopped || !s.expect) return;
      s.expect = false;
      try {
        if (s.open) s.settle(s.open);
        const frame = { seq: sequence(), done: false };
        const el = hit(x, y), facts = el ? inspect(el, false) : null;
        s.frames++; s.last = clock();
        if (witnessOf(rev.doc ?? '', facts ? el : null, facts) !== witness) s.mismatch++;
        s.open = frame;
        post(() => { if (!s.stopped) s.settle(frame); });
      } catch { s.late++; }
      // Never sample for long: an abandoned window just ends, and is then not
      // collected as sampled.
      if (clock() - s.started > 1000) stopSampling(s);
    });
    // Re-observing in every animation frame makes the observer report once in
    // that frame's ResizeObserver phase. The element under the point is deep
    // in the tree, which leaves the page's own observer loop depths alone.
    const node = target ?? document.documentElement;
    const tick = first => {
      if (s.stopped) return;
      if (!first && s.expect) s.missed++;
      try {
        sizeDisconnect(s.watcher); sizeObserve(s.watcher, node, { box: 'border-box' });
        s.expect = !first;
        invoke(frameRequest, globalThis, () => tick(false));
      } catch { s.missed++; stopSampling(s); }
    };
    tick(true);
    sampler = s;
    return s.id;
  };
  // End the window `id` at this instant: null unless it is still the one
  // sampling (not replaced, not expired).
  const collectSampling = id => {
    const s = sampler;
    if (!s || s.id !== id) return null;
    // A frame whose observer phase never reported, or a chain of animation
    // frames that stopped (no recent observation), leaves frames unobserved.
    if (s.expect || !s.frames || clock() - s.last > 150) s.missed++;
    try { if (s.open) s.settle(s.open); } catch { s.late++; }
    stopSampling(s);
    return { frames: s.frames, missed: s.missed, mismatch: s.mismatch, late: s.late };
  };
  const preview = (x, y, revisionKey) => {
    const el = hit(x, y);
    if (!el) return null;
    // A root introduced through another realm/native parser may not have
    // reached the incremental observer. Preview cannot certify that coverage.
    for (let node = el; node; node = parent(node)) {
      const root = getRoot(node);
      if (root instanceof ShadowRoot && !globalThis[revisionKey]?.observes?.(root)) return { uncovered: true };
    }
    const facts = inspect(el);
    if (!facts) return null;
    const box = boxOf(el);
    // No accessible-name, labels, text traversal, value read, or pN allocation.
    return { identity: identityOf(el), tag: facts.tag.slice(0, 32), role: roleOf(el),
      rect: { x: box.left, y: box.top, width: box.width, height: box.height }, facts };
  };

  // One synchronous observation of this document at (x, y): revision tuple,
  // the hit element and its geometry, hit-relevant running animations and
  // recently changed confined boxes with their current extents. JavaScript
  // cannot interleave, so every field describes the same instant.
  //   opts.watch      start a subtree watch on the hit element
  //   opts.clean      { id } verify that an earlier watch saw no change
  //   opts.since      journal sequence; with opts.known (id -> extent at
  //                   that time) decide whether changes since then can
  //                   reach (x, y) or the hit element
  //   opts.collect    end the sampling window with this id first and report
  //                   it as out.sampled (null when it did not sample throughout)
  //   opts.arm        start a sampling window at this observation (out.window)
  const locate = (x, y, revisionKey, opts = {}) => {
    const rev = globalThis[revisionKey];
    const fast = typeof rev?.fast === 'function';
    const sampled = opts.collect ? collectSampling(opts.collect) : undefined;
    const out = { doc: rev?.doc ?? '', r: fast ? rev.fast() : 0, seq: fast ? rev.seq() : 0, covered: fast && rev.covered(),
      x: scrollX, y: scrollY, w: innerWidth, h: innerHeight, hit: null, uncovered: false, anim: [], hot: [] };
    if (opts.collect) out.sampled = sampled;
    const budget = { left: 4000 };
    for (const animation of fast ? rev.animations() : []) {
      const facts = animationFacts(animation, budget);
      if (facts) out.anim.push({ id: facts.id, kind: facts.kind, ext: facts.ext });
    }
    const recent = fast ? rev.recent(5000) : { movers: [], regions: [] };
    for (const node of recent.movers) out.hot.push({ id: objectId(node), ext: extentOf(node, budget) });
    for (const node of recent.regions) out.hot.push({ id: objectId(node), ext: svgExtent(node, budget) });
    const el = hit(x, y);
    if (opts.since !== undefined) out.verdict = judge(rev, opts, el, x, y, budget);
    if (el) for (let node = el; node; node = parent(node)) {
      const root = getRoot(node);
      if (root instanceof ShadowRoot && !rev?.observes?.(root)) out.uncovered = true;
    }
    const facts = el ? inspect(el, false) : null;
    if (facts) {
      out.hit = { identity: identityOf(el), tag: facts.tag.slice(0, 32), role: roleOf(el), rect: plainBox(el), facts };
      if (opts.clean) out.hit.clean = watchClean(opts.clean, el);
      if (opts.watch) out.hit.watch = watch(el);
    }
    if (opts.arm && fast && typeof rev.seq === 'function') out.window = startSampling(x, y, rev, witnessOf(out.doc, facts ? el : null, facts), facts ? el : null);
    return out;
  };
  // Could a change journaled after opts.since affect what is at (x, y)?
  // opts.known maps each box that was changing then to its extent at that
  // instant (opts.raw, inside one capture bracket) or to the region it was
  // certified to stay in (a remembered screenshot).
  const judge = (rev, opts, el, x, y, budget) => {
    if (typeof rev?.changes !== 'function') return 'unbounded';
    const changes = rev.changes(opts.since);
    if (changes.unbounded) return 'unbounded';
    for (const [list, extent] of [[changes.movers, node => extentOf(node, budget)], [changes.regions, node => svgExtent(node, budget)]]) {
      for (const node of list) {
        const id = objectId(node), then = opts.known?.[id];
        if (then === undefined) return 'unknown';
        if (el && encloses(node, el)) return 'target';
        const now = extent(node);
        const areas = opts.raw ? [region(then, now)] : [then, region(now, now)];
        if (areas.some(area => !area)) return 'unbounded';
        if (areas.some(area => covers(area, x, y))) return 'near';
      }
    }
    return 'ok';
  };
  // Strict summary of the element at (x, y) when it is still the expected
  // node: one synchronous read, so its facts and geometry belong together.
  const commitRead = (x, y, identity, cleanId) => {
    const el = hit(x, y);
    if (!el || identityOf(el) !== identity) return { error: 'moved' };
    if (cleanId && !watchClean(cleanId, el)) return { error: 'changed' };
    const facts = inspect(el, false);
    if (!facts) return { error: 'hidden' };
    if (facts.animated) return { error: 'animating' };
    return { summary: summarize(el), rect: geometry(el) };
  };
  const unsample = id => { if (sampler?.id === id) stopSampling(sampler); };
  Object.defineProperty(globalThis, key, { value: Object.freeze({ hit, inspect, summarize, identityOf, preview, geometry, locate, commitRead, unsample }), writable: false, configurable: false });
}

function clipped(box, viewport) {
  if (!box) return null;
  const x = Math.max(0, box.x), y = Math.max(0, box.y);
  const right = Math.min(viewport.width, box.x + box.width), bottom = Math.min(viewport.height, box.y + box.height);
  return right > x && bottom > y ? { x, y, width: right - x, height: bottom - y } : null;
}
const intersect = (a, b) => {
  const x = Math.max(a.x, b.x), y = Math.max(a.y, b.y), right = Math.min(a.x + a.width, b.x + b.width), bottom = Math.min(a.y + a.height, b.y + b.height);
  return right > x && bottom > y ? { x, y, width: right - x, height: bottom - y } : null;
};
const union = (a, b) => {
  const x = Math.min(a.x, b.x), y = Math.min(a.y, b.y);
  return { x, y, width: Math.max(a.x + a.width, b.x + b.width) - x, height: Math.max(a.y + a.height, b.y + b.height) - y };
};
// Where an extent { r, c } observed at two instants can have been in between
// (null: anywhere). The two reads around a capture are tens of milliseconds
// apart: the hull of both border-box unions, grown by a share of its size,
// covers rotation and easing in that window; a clip that bounds the subtree
// at both instants bounds it in between. Same as region() in the probe.
const region = (a, b) => {
  if (!a || !b) return null;
  let motion = null;
  if (a.r && b.r) {
    const hull = union(a.r, b.r), margin = 2 + Math.min(48, 0.15 * Math.max(hull.width, hull.height));
    motion = { x: hull.x - margin, y: hull.y - margin, width: hull.width + 2 * margin, height: hull.height + 2 * margin };
  }
  const bound = a.c && b.c ? union(a.c, b.c) : null;
  if (motion && bound) return intersect(motion, bound) ?? { x: -1e6, y: -1e6, width: 0, height: 0 };
  return motion ?? bound;
};
const covers = (rect, x, y) => !!rect && x >= rect.x && y >= rect.y && x <= rect.x + rect.width && y <= rect.y + rect.height;
const sameRect = (a, b) => !!a && !!b && a.x === b.x && a.y === b.y && a.width === b.width && a.height === b.height;
// How the frames of a capture window looked at the point in one document
// (startSampling in the probe): "differs" when some frame showed something
// else there or was written to after its observation (that frame may be the
// one captured); "throughout" when every frame was observed and showed
// exactly what the observations that bracket the capture show.
const sampling = value => {
  const sampled = value?.sampled;
  if (sampled && (sampled.mismatch > 0 || sampled.late > 0)) return 'differs';
  return sampled && sampled.frames > 0 && sampled.missed === 0 ? 'throughout' : 'unsampled';
};
const witnessOf = value => JSON.stringify([value.doc, value.x, value.y, value.w, value.h, value.hit && [value.hit.identity, value.hit.tag, value.hit.rect,
  value.hit.facts.transformed, value.hit.facts.left, value.hit.facts.top, value.hit.facts.width, value.hit.facts.height]]);

export class BrowserPicker {
  constructor(session, HTTPError) {
    this.session = session;
    this.HTTPError = HTTPError;
    this.key = `__pogoPick_${randomBytes(12).toString('hex')}`;
    this.frames = new WeakMap();
    this.nextRef = 0;
    this.pending = new Map();
    this.previews = new Map();
    // Screenshots shown for selection, per page: version -> what is known
    // about the page at capture time (see rememberFrame / certify).
    this.shots = new WeakMap();
  }

  async init() { await this.session.context.addInitScript(installProbe, { key: this.key }); }

  // A frame version names one screenshot. Its revision field is the page
  // revision (hex) for strict frames, and an opaque tag for frames that were
  // certified at a point ("c-...") or captured while changing ("u-...").
  // Every other field binds the generation, tab, document, visual epoch,
  // control epoch and viewport, which still have to match exactly.
  scope(version) {
    const parts = String(version).split(':');
    if (parts.length !== 7) return null;
    parts[4] = '*';
    return parts.join(':');
  }
  mint(meta, kind) {
    const parts = this.session.version(meta).split(':');
    parts[4] = `${kind}-${randomBytes(12).toString('hex')}`;
    return parts.join(':');
  }
  remember(meta, record) {
    let shots = this.shots.get(meta);
    if (!shots) this.shots.set(meta, shots = new Map());
    shots.delete(record.version); shots.set(record.version, record);
    while (shots.size > 6) shots.delete(shots.keys().next().value);
    return record.version;
  }
  // Called by session.frame() after each /frame capture. A stable capture
  // keeps the per-frame revision tuples it was taken at; a changing one gets
  // an "unverified" version that only point certification can use.
  rememberFrame(meta, { version, identity, viewport, frames, covered }) {
    if (!version) return this.remember(meta, { version: this.mint(meta, 'u'), kind: 'unverified', identity, viewport: { ...viewport }, capturedAt: Date.now() });
    return this.remember(meta, { version, kind: 'strict', identity, viewport: { ...viewport }, capturedAt: Date.now(), covered,
      frames: new Map((frames ?? []).map(([frame, tuple]) => [frame, { ...tuple }])) });
  }

  ready(body, generation, meta, { scoped = false } = {}) {
    const s = this.session;
    s.assertLive();
    const versionMatches = scoped ? this.scope(body.version) !== null && this.scope(body.version) === this.scope(s.version(meta)) : s.version(meta) === body.version;
    if (s.phase !== 'ready' || s.controlFor?.(meta).phase === 'takeover' || s.operationTouches?.(meta) || s.liveActions?.has(meta) || s.contextBlocked?.() || (meta.id === s.active && (s.rawAction || s.inOperation)) || s.dialog?.page === meta.page || s.devtools?.isPaused(meta) || s.devtools?.isBlocked(meta) ||
      s.pages.get(meta.id) !== meta || meta.page.isClosed() || body.tab_id !== meta.id || body.context_ref !== undefined && body.context_ref !== s.contextRef ||
      s.generation !== generation || !versionMatches) {
      throw new this.HTTPError(409, 'page changed or is busy; refresh the frame before selecting an element', 'PICK_FRAME_STALE');
    }
  }

  async pick(body) {
    const tokenized = body?.preview_token !== undefined;
    return this.observe(body, false, async (meta, check) => {
      if (tokenized) {
        if (typeof body.preview_token !== 'string' || !/^pv_[a-f0-9]{48}$/.test(body.preview_token)) throw new this.HTTPError(400, 'preview_token must be an issued preview capability');
        const token = this.previews.get(body.preview_token);
        this.previews.delete(body.preview_token);
        if (!token || token.expires <= Date.now() || token.meta !== meta || token.context !== this.session.contextRef || token.generation !== this.session.generation || token.version !== body.version || token.x !== body.x || token.y !== body.y || token.controlEpoch !== (this.session.controlFor?.(meta).epoch ?? 0)) throw new this.HTTPError(409, 'element preview expired or changed; preview the current position again');
        return this.readLocal(body, check, meta, token);
      }
      return this.read(body, check, meta);
    }, { scoped: tokenized });
  }

  async preview(body) {
    if (!body || typeof body.context_ref !== 'string' || Object.keys(body).some(key => !['x', 'y', 'tab_id', 'context_ref', 'version'].includes(key))) throw new this.HTTPError(400, 'preview requires a bound context, tab and displayed frame version');
    return this.observe(body, true, (meta, check) => this.readPreview(body, check, meta), { scoped: true });
  }

  async observe(body, preview, read, { scoped = false } = {}) {
    const s = this.session;
    if (!body || !Number.isFinite(body.x) || !Number.isFinite(body.y) || body.x < 0 || body.y < 0 ||
      typeof body.version !== 'string' || !body.version || body.version.length > 256 || typeof body.tab_id !== 'string' || !/^t[1-9]\d{0,9}$/.test(body.tab_id)) {
      throw new this.HTTPError(400, 'pick requires viewport coordinates, tab_id and a displayed frame version');
    }
    const meta = body.context_ref === undefined ? s.page() : s.selectedPage({ tab_id: body.tab_id, context_ref: body.context_ref });
    const viewport = s.viewport(meta);
    if (body.x >= viewport.width || body.y >= viewport.height) throw new this.HTTPError(400, 'pick coordinates must be inside the selected page viewport');
    if (body.context_ref === undefined && meta.id !== body.tab_id) throw new this.HTTPError(409, 'non-active tab picking requires context_ref');
    if (this.pending.has(meta)) throw new this.HTTPError(409, 'another element observation is still pending on this tab', 'PICK_OBSERVATION_PENDING');
    const generation = s.generation;
    const actionSequence = meta.actionSequence ?? 0;
    this.ready(body, generation, meta, { scoped });
    s.touch();
    const budget = preview ? 750 : 1500, deadline = Date.now() + budget;
    const check = () => {
      if (Date.now() > deadline) throw new this.HTTPError(504, 'element observation timed out', 'PICK_OBSERVATION_PENDING');
      this.ready(body, generation, meta, { scoped });
      if ((meta.actionSequence ?? 0) !== actionSequence) throw new this.HTTPError(409, 'browser action started during observation; refresh the frame', 'PICK_FRAME_STALE');
    };
    check.deadline = deadline;
    const pending = Promise.resolve().then(() => { check(); return read(meta, check); }).finally(() => { if (this.pending.get(meta) === pending) this.pending.delete(meta); });
    this.pending.set(meta, pending);
    let timer;
    try {
      return await Promise.race([pending, new Promise((_, reject) => { timer = setTimeout(() => reject(new this.HTTPError(504, 'element observation timed out', 'PICK_OBSERVATION_PENDING')), budget); })]);
    } finally { clearTimeout(timer); }
  }

  // Legacy strict path (token-free /pick): a whole-page revision binds it.
  async hit(frame, x, y, depth, check, offset = { x: 0, y: 0 }, bounds = { x: 0, y: 0, ...this.session.viewport() }) {
    check();
    const handle = await frame.evaluateHandle(({ key, x, y }) => globalThis[key]?.hit(x, y) ?? null, { key: this.key, x, y });
    const el = handle.asElement();
    if (!el) { await handle.dispose(); return null; }
    let retained = false;
    try {
      check();
      const facts = await el.evaluate((el, key) => globalThis[key]?.inspect(el) ?? null, this.key);
      check();
      if (!facts) return null;
      if (facts.animated) throw new this.HTTPError(409, 'selected element is animating; wait for it to settle and refresh the frame');
      if (['iframe', 'frame'].includes(facts.tag)) {
        const cx = x - facts.left, cy = y - facts.top;
        if (!facts.transformed && depth < 8 && cx >= 0 && cy >= 0 && cx < facts.width && cy < facts.height) {
          const child = await el.contentFrame();
          if (child) {
            const nextOffset = { x: offset.x + facts.left, y: offset.y + facts.top };
            const right = Math.min(bounds.x + bounds.width, nextOffset.x + facts.width), bottom = Math.min(bounds.y + bounds.height, nextOffset.y + facts.height);
            const clip = { x: Math.max(bounds.x, nextOffset.x), y: Math.max(bounds.y, nextOffset.y) };
            clip.width = Math.max(0, right - clip.x); clip.height = Math.max(0, bottom - clip.y);
            const found = clip.width && clip.height ? await this.hit(child, cx, cy, depth + 1, check, nextOffset, clip) : null;
            if (found) return found;
          }
        }
        retained = true;
        return { el, frame, offset, bounds, fallback: 'frame' };
      }
      retained = true;
      return { el, frame, offset, bounds };
    } finally { if (!retained) await handle.dispose(); }
  }

  // Locate (x, y) through the frame tree with one synchronous evaluation per
  // document. Child frames are resolved from the iframe element that was
  // just hit (identity-checked), so a level always continues the level above.
  async locate(meta, point, check, { levelOptions = () => ({}), children = new Map() } = {}) {
    const s = this.session, viewport = s.viewport(meta), levels = [];
    let frame = meta.page.mainFrame(), x = point.x, y = point.y, offset = { x: 0, y: 0 }, bounds = { x: 0, y: 0, ...viewport };
    for (let depth = 0; ; depth++) {
      check();
      const opts = levelOptions(frame, levels.length);
      const value = await frame.evaluate(({ key, revisionKey, x, y, opts }) => globalThis[key]?.locate(x, y, revisionKey, opts) ?? null,
        { key: this.key, revisionKey: s.revisionKey, x, y, opts });
      check();
      if (!value) throw new this.HTTPError(409, 'page observation is not ready; refresh the frame', 'PICK_FRAME_STALE');
      const level = { frame, x, y, offset, bounds, value, witness: witnessOf(value) };
      levels.push(level);
      const hit = value.hit;
      if (!hit || !['iframe', 'frame'].includes(hit.tag)) break;
      const facts = hit.facts, cx = x - facts.left, cy = y - facts.top;
      if (facts.transformed || depth >= 8 || cx < 0 || cy < 0 || cx >= facts.width || cy >= facts.height) { level.fallback = true; break; }
      const nextOffset = { x: offset.x + facts.left, y: offset.y + facts.top };
      const clip = intersect(bounds, { ...nextOffset, width: facts.width, height: facts.height });
      if (!clip) { level.fallback = true; break; }
      const child = await this.childFrame(frame, x, y, hit.identity, check, children);
      if (!child) { level.fallback = true; break; }
      frame = child; x = cx; y = cy; offset = nextOffset; bounds = clip;
    }
    // The deepest level with an element names it; an empty child document
    // leaves the iframe container as the selectable element.
    let index = levels.length - 1;
    if (!levels[index].value.hit && index > 0) { index--; levels[index].fallback = true; levels.length = index + 1; }
    const last = levels[index], found = last.value.hit;
    let element = null;
    if (found) {
      const rect = intersect({ x: last.offset.x + found.rect.x, y: last.offset.y + found.rect.y, width: found.rect.width, height: found.rect.height }, last.bounds);
      if (rect) element = { tag: found.tag, role: found.role, rect, ...(last.fallback ? { fallback: 'frame' } : {}) };
    }
    return { levels, element, identity: found?.identity, animated: !!found?.facts.animated, uncovered: levels.some(level => level.value.uncovered) };
  }

  async childFrame(frame, x, y, identity, check, children) {
    const cacheKey = `${identity}`;
    if (children.has(cacheKey)) return children.get(cacheKey);
    const handle = await frame.evaluateHandle(({ key, x, y, identity }) => {
      const probe = globalThis[key], el = probe?.hit(x, y);
      return el && probe.identityOf(el) === identity ? el : null;
    }, { key: this.key, x, y, identity });
    try {
      check();
      const el = handle.asElement();
      if (!el) throw new this.HTTPError(409, 'frame element changed during preview; refresh the frame', 'PICK_TARGET_CHANGING');
      const child = await el.contentFrame();
      check();
      children.set(cacheKey, child);
      return child;
    } finally { await handle.dispose(); }
  }

  // Is the screenshot `record` still a correct background for a box at this
  // point, without a new capture? Only the documents on the path to the
  // point matter: another iframe's content cannot move or cover it.
  unchangedSince(record, located) {
    if (!record || record.kind === 'unverified' || located.uncovered) return false;
    for (const level of located.levels) {
      const then = record.frames?.get(level.frame), now = level.value;
      if (!then || then.d !== now.doc || !then.covered || !now.covered || then.x !== now.x || then.y !== now.y || then.w !== now.w || then.h !== now.h) return false;
      if (record.kind === 'strict') {
        // Only revision equality is known; positions of running animations
        // at capture time were not recorded.
        if (then.r !== now.r || now.anim.length) return false;
        continue;
      }
      if (then.r !== now.r && now.verdict !== 'ok') return false;
      for (const animation of now.anim) {
        const before = then.anim.get(animation.id), current = animation.kind === 'self' ? region(animation.ext, animation.ext) : null;
        if (!before || !current || covers(before, level.x, level.y) || covers(current, level.x, level.y)) return false;
      }
    }
    return true;
  }

  // Was the page at the point identical on both sides of the capture?
  // Witnesses (hit identity, geometry, frame boxes, scroll) must match, and
  // in every document on the path either every frame of the capture window
  // was observed at the point as at both reads (sampling() "throughout"), or
  // any journaled change between the reads is confined away from the point
  // and the element. No transform-like animation may come near the point.
  stableAcross(before, after) {
    if (before.levels.length !== after.levels.length || before.identity !== after.identity || !sameRect(before.element?.rect, after.element?.rect)) return false;
    for (let index = 0; index < before.levels.length; index++) {
      const a = before.levels[index], b = after.levels[index];
      if (a.frame !== b.frame || a.witness !== b.witness || !!a.fallback !== !!b.fallback) return false;
      // A frame that showed something else is never certified, whatever the
      // journal says. A document sampled throughout may change anywhere else,
      // and layout-affecting animations run on the main thread, which observed
      // every frame. A transform-like ("self") animation can run on the
      // compositor and show a moment that no observation saw: it stays bounded
      // by position.
      const frames = sampling(b.value);
      if (frames === 'differs') return false;
      const sampled = frames === 'throughout';
      if (a.value.r !== b.value.r && b.value.verdict !== 'ok' && !sampled) return false;
      const bounded = list => sampled ? list.filter(animation => animation.kind === 'self') : list;
      const earlier = new Map(bounded(a.value.anim).map(animation => [animation.id, animation])), later = bounded(b.value.anim);
      if (earlier.size !== later.length) return false;
      for (const animation of later) {
        const first = earlier.get(animation.id), area = first && animation.kind === 'self' ? region(first.ext, animation.ext) : null;
        if (!area || covers(area, b.x, b.y)) return false;
      }
    }
    const last = after.levels.at(-1).value.hit;
    return !after.animated && (!last || last.clean === true);
  }

  // Remember a screenshot certified at a point (see stableAcross).
  certify(meta, before, after, identity, viewport, point, watch) {
    const frames = new Map();
    for (let index = 0; index < after.levels.length; index++) {
      const a = before.levels[index].value, b = after.levels[index].value;
      const hot = new Map(), anim = new Map();
      for (const animation of b.anim) anim.set(animation.id, region(a.anim.find(item => item.id === animation.id)?.ext, animation.ext));
      const earlier = new Map(a.hot.map(item => [item.id, item.ext]));
      for (const item of b.hot) hot.set(item.id, earlier.has(item.id) ? region(earlier.get(item.id), item.ext) : null);
      frames.set(after.levels[index].frame, { d: b.doc, r: b.r, seq: b.seq, covered: a.covered && b.covered, x: b.x, y: b.y, w: b.w, h: b.h, anim, hot });
    }
    // The point it was certified at, with the observation of every document
    // on the path and the element's subtree watch started before the capture.
    const certified = { x: point.x, y: point.y, identity: after.identity, levels: after.levels.map(level => ({ frame: level.frame, witness: level.witness })), watch };
    return this.remember(meta, { version: this.mint(meta, 'c'), kind: 'certified', identity, viewport: { ...viewport }, capturedAt: Date.now(), frames, point: certified });
  }
  // A certified screenshot stays exact at the point it was certified at for
  // as long as that point observes the same and the element's own subtree is
  // untouched since before the capture, whatever changed elsewhere.
  sameAsCertified(record, located) {
    const point = record?.kind === 'certified' ? record.point : null;
    if (!point || located.identity !== point.identity || located.levels.length !== point.levels.length) return false;
    if (located.levels.some((level, index) => level.frame !== point.levels[index].frame || level.witness !== point.levels[index].witness)) return false;
    return located.levels.at(-1).value.hit?.clean === true;
  }

  issue(meta, version, body, located, watch) {
    const s = this.session, now = Date.now();
    for (const [token, record] of this.previews) if (record.expires <= now || s.pages.get(record.meta.id) !== record.meta) this.previews.delete(token);
    const own = [...this.previews].filter(([, record]) => record.meta === meta);
    while (own.length >= 32) this.previews.delete(own.shift()[0]);
    while (this.previews.size >= 512) this.previews.delete(this.previews.keys().next().value);
    const token = `pv_${randomBytes(24).toString('hex')}`;
    this.previews.set(token, { meta, identity: located.identity, context: s.contextRef, generation: s.generation,
      controlEpoch: s.controlFor?.(meta).epoch ?? 0, version, x: body.x, y: body.y, expires: now + 3000,
      levels: located.levels.map(level => ({ frame: level.frame, witness: level.witness })), watch });
    return token;
  }

  async readPreview(body, check, meta) {
    const s = this.session, viewport = s.viewport(meta);
    const record = this.shots.get(meta)?.get(body.version);
    const response = { context_ref: s.contextRef, version: body.version, tab_id: body.tab_id, viewport, element: null };
    const children = new Map();
    // 1. The displayed screenshot is still exact for this point.
    const certifiedHere = record?.kind === 'certified' && record.point.x === body.x && record.point.y === body.y ? record.point : null;
    const known = frame => {
      const then = record?.kind === 'certified' ? record.frames.get(frame) : null;
      return { watch: true, ...(then ? { since: then.seq, known: Object.fromEntries([...then.hot].filter(([, extent]) => extent !== undefined)) } : {}),
        ...(certifiedHere?.watch.frame === frame && certifiedHere.watch.id ? { clean: certifiedHere.watch.id } : {}) };
    };
    let before = await this.locate(meta, body, check, { children, levelOptions: frame => known(frame) });
    if (!before.element) return response;
    if (before.animated) throw new this.HTTPError(409, 'selected element is animating; wait for it to settle', 'PICK_TARGET_CHANGING');
    const watchOf = located => ({ frame: located.levels.at(-1).frame, id: located.levels.at(-1).value.hit?.watch });
    if (this.unchangedSince(record, before)) {
      const token = this.issue(meta, body.version, body, before, watchOf(before));
      return { ...response, element: before.element, preview_token: token, expires_in_ms: 3000 };
    }
    // The displayed screenshot was certified at exactly this point: a click
    // right after the hover commits what that screenshot shows, even while
    // other parts of the page keep changing. The token keeps the watch that
    // started before that capture, so a later content change still refuses.
    if (this.sameAsCertified(record, before)) {
      const token = this.issue(meta, body.version, body, before, certifiedHere.watch);
      return { ...response, element: before.element, preview_token: token, expires_in_ms: 3000 };
    }
    // A shadow root on the path that the change journal does not observe
    // could change unseen between the two reads: refresh instead (the strict
    // frame capture runs the full discovery scan).
    if (before.uncovered) throw new this.HTTPError(409, 'page observation coverage is incomplete at this position; refresh the frame', 'PICK_FRAME_STALE');
    // 2. Certify a fresh screenshot at this point: the same observation on
    // both sides of the capture and, through sampling windows opened right
    // before it in every document on the path, in every frame in between.
    // A few retries absorb a change that does reach the point.
    for (let attempt = 0; attempt < 3; attempt++) {
      before = await this.locate(meta, body, check, { children, levelOptions: () => ({ watch: true, arm: true }) });
      const open = new Map(before.levels.filter(level => level.value.window).map(level => [level.frame, level.value.window]));
      try {
        if (!before.element) return response;
        if (before.animated) throw new this.HTTPError(409, 'selected element is animating; wait for it to settle', 'PICK_TARGET_CHANGING');
        if (before.uncovered) throw new this.HTTPError(409, 'page observation coverage is incomplete at this position; refresh the frame', 'PICK_FRAME_STALE');
        check();
        const remaining = Math.max(1, Math.min(600, check.deadline - Date.now() - 60));
        const data = await s.devtools.capturePixels(meta, remaining).catch(error => {
          if (/FRAME_CAPTURE_(PENDING|TIMEOUT)/.test(error.message)) throw new this.HTTPError(409, 'page capture is busy; preview again', 'PICK_TARGET_CHANGING');
          throw error;
        });
        check();
        const watched = watchOf(before);
        const after = await this.locate(meta, body, check, { children, levelOptions: (frame, depth) => {
          const level = before.levels[depth];
          if (!level || level.frame !== frame) return {};
          const extents = Object.fromEntries(level.value.hot.map(item => [item.id, item.ext]));
          open.delete(frame);
          return { since: level.value.seq, known: extents, raw: true, ...(level.value.window ? { collect: level.value.window } : {}), ...(depth === before.levels.length - 1 && watched.id ? { clean: watched.id } : {}) };
        } });
        if (!after.element) return response;
        if (after.animated) throw new this.HTTPError(409, 'selected element is animating; wait for it to settle', 'PICK_TARGET_CHANGING');
        if (after.uncovered) throw new this.HTTPError(409, 'page observation coverage is incomplete at this position; refresh the frame', 'PICK_FRAME_STALE');
        if (this.stableAcross(before, after)) {
          const version = this.certify(meta, before, after, s.frameIdentity(meta), viewport, body, watched);
          const token = this.issue(meta, version, body, after, watched);
          // The element, rectangle and token belong to the certified screenshot,
          // so the reply names its version; a client that cannot display it
          // (an older page) sees a mismatch and draws nothing.
          return { ...response, version, element: after.element, preview_token: token, expires_in_ms: 3000,
            frame: { version, identity: s.frameIdentity(meta), jpeg: data.toString('base64') } };
        }
      } finally { this.release(open); }
    }
    throw new this.HTTPError(409, 'the page keeps changing at this position; try again when it settles', 'PICK_TARGET_CHANGING');
  }

  // Stop sampling windows that were opened but not collected (the path
  // changed or the attempt ended early). Best effort: they also end by
  // themselves after a second.
  release(open) {
    for (const [frame, id] of open) frame.evaluate(({ key, id }) => globalThis[key]?.unsample?.(id), { key: this.key, id }).catch(() => {});
    open.clear();
  }

  // Strict read for a preview token. The same node must
  // still be at the point with identical witnesses in every document on the
  // path, read on both sides of one synchronous summary.
  async readLocal(body, check, meta, token) {
    const s = this.session, children = new Map();
    const matches = located => {
      if (located.identity !== token.identity || !located.element) return false;
      return located.levels.length === token.levels.length && located.levels.every((level, index) => level.frame === token.levels[index].frame && level.witness === token.levels[index].witness);
    };
    const first = await this.locate(meta, body, check, { children });
    if (!first.element || first.identity !== token.identity) throw new this.HTTPError(409, 'selected node no longer matches this position; select the element again', 'PICK_FRAME_STALE');
    if (!matches(first)) throw new this.HTTPError(409, 'element moved since it was previewed; preview it again', 'PICK_FRAME_STALE');
    const last = first.levels.at(-1);
    const cleanId = token.watch?.frame === last.frame ? token.watch.id : undefined;
    if (token.watch && !cleanId) throw new this.HTTPError(409, 'element changed since it was previewed; preview it again', 'PICK_FRAME_STALE');
    check();
    const observation = await last.frame.evaluate(({ key, x, y, identity, cleanId }) => globalThis[key]?.commitRead(x, y, identity, cleanId) ?? null,
      { key: this.key, x: last.x, y: last.y, identity: token.identity, cleanId });
    check();
    if (!observation || observation.error) {
      const reason = observation?.error;
      throw new this.HTTPError(409, reason === 'changed' ? 'element changed since it was previewed; preview it again' : reason === 'animating' ? 'selected element is animating; wait for it to settle' : 'selected node no longer matches this position; select the element again', 'PICK_FRAME_STALE');
    }
    const second = await this.locate(meta, body, check, { children });
    if (!matches(second) || second.levels.length !== first.levels.length || second.levels.some((level, index) => level.witness !== first.levels[index].witness)) {
      throw new this.HTTPError(409, 'element moved during observation; refresh the frame', 'PICK_FRAME_STALE');
    }
    const box = observation.rect, rect = first.element.rect;
    if (!sameRect({ x: last.offset.x + box.x, y: last.offset.y + box.y, width: box.width, height: box.height }, { x: last.offset.x + last.value.hit.rect.x, y: last.offset.y + last.value.hit.rect.y, width: last.value.hit.rect.width, height: last.value.hit.rect.height })) {
      throw new this.HTTPError(409, 'element moved during observation; refresh the frame', 'PICK_FRAME_STALE');
    }
    let entry = this.frames.get(last.frame);
    const stamp = `${meta.id}:${meta.version}`;
    if (!entry || entry.stamp !== stamp) { entry = { stamp, refs: new Map() }; this.frames.set(last.frame, entry); }
    const summary = observation.summary;
    let ref = entry.refs.get(summary.identity);
    if (!ref) {
      if (entry.refs.size >= 2048) throw new this.HTTPError(409, 'element observation limit reached for this document');
      ref = `p${++this.nextRef}`;
      entry.refs.set(summary.identity, ref);
    }
    const { identity, ...facts } = summary;
    const element = { ...facts, ref, rect, ...(last.frame !== meta.page.mainFrame() ? { frame_url: last.frame.url().slice(0, 4096) } : {}), ...(first.element.fallback ? { fallback: first.element.fallback } : {}) };
    return { context_ref: s.contextRef, version: body.version, tab_id: body.tab_id, url: meta.page.url().slice(0, 4096), title: meta.title.slice(0, 300), viewport: s.viewport(meta), element };
  }

  async read(body, check, meta) {
    const s = this.session;
    await s.refreshRevision(s.observation(), meta, { unbounded: true });
    check();
    if (meta.revisionCovered === false) throw new this.HTTPError(409, 'page observation coverage is incomplete; this page cannot be picked reliably');
    const found = await this.hit(meta.page.mainFrame(), body.x, body.y, 0, check, { x: 0, y: 0 }, { x: 0, y: 0, ...s.viewport(meta) });
    let element = null;
    try {
      if (found) {
        const observation = await found.el.evaluate((el, key) => {
          const probe = globalThis[key]; return probe ? { summary: probe.summarize(el), rect: probe.geometry(el) } : null;
        }, this.key);
        const summary = observation?.summary;
        const box = observation?.rect;
        const local = box && clipped({ x: box.x + found.offset.x - found.bounds.x, y: box.y + found.offset.y - found.bounds.y, width: box.width, height: box.height }, found.bounds);
        const rect = local && { ...local, x: local.x + found.bounds.x, y: local.y + found.bounds.y };
        check();
        if (summary && rect && body.x >= rect.x - 0.01 && body.y >= rect.y - 0.01 && body.x <= rect.x + rect.width + 0.01 && body.y <= rect.y + rect.height + 0.01) {
          let entry = this.frames.get(found.frame);
          const stamp = `${meta.id}:${meta.version}`;
          if (!entry || entry.stamp !== stamp) { entry = { stamp, refs: new Map() }; this.frames.set(found.frame, entry); }
          let ref = entry.refs.get(summary.identity);
          if (!ref) {
            if (entry.refs.size >= 2048) throw new this.HTTPError(409, 'element observation limit reached for this document');
            ref = `p${++this.nextRef}`;
            entry.refs.set(summary.identity, ref);
          }
          const { identity, ...facts } = summary;
          element = { ref, ...facts, rect, ...(found.frame !== meta.page.mainFrame() ? { frame_url: found.frame.url().slice(0, 4096) } : {}), ...(found.fallback ? { fallback: found.fallback } : {}) };
        } else if (summary && rect) throw new this.HTTPError(409, 'element moved during observation; refresh the frame');
      }
      await s.refreshRevision(s.observation(), meta, { unbounded: true });
      check();
      return { context_ref: s.contextRef, version: body.version, tab_id: body.tab_id, url: meta.page.url().slice(0, 4096), title: meta.title.slice(0, 300), viewport: s.viewport(meta), element };
    } finally { if (found) await found.el.dispose(); }
  }
}
