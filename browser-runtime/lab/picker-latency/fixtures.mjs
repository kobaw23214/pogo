// Local "complex website" fixtures for element-picker latency measurements.
// Every page is generated here; nothing is fetched from the internet. Two
// origins (127.0.0.1 and localhost on the same port) provide real
// cross-origin iframes. Query flags turn individual behaviours on, so one
// difficulty can be measured at a time and all of them together.
import http from 'node:http';

const css = `*{box-sizing:border-box}body{margin:0;font:15px/1.45 system-ui,sans-serif;color:#1d2430;background:#f6f7f9}
header{position:sticky;top:0;z-index:5;height:56px;display:flex;align-items:center;gap:18px;padding:0 24px;background:#fff;border-bottom:1px solid #dde1e6}
header .logo{font-weight:700;font-size:20px}header nav a{margin-right:14px;color:#2856c7;text-decoration:none}
.spinner{width:22px;height:22px;border:3px solid #ccd;border-top-color:#2856c7;border-radius:50%;animation:spin .8s linear infinite}
@keyframes spin{to{transform:rotate(360deg)}}
.pulse{display:inline-block;padding:2px 8px;border-radius:9px;background:#d33;color:#fff;font-size:12px;animation:pulse 1.2s ease-in-out infinite}
@keyframes pulse{50%{transform:scale(1.15)}}
.marquee{position:relative;overflow:hidden;width:260px;height:22px;white-space:nowrap}
.marquee span{position:absolute;animation:slide 6s linear infinite}@keyframes slide{from{transform:translateX(260px)}to{transform:translateX(-100%)}}
main{display:grid;grid-template-columns:760px 380px;gap:24px;padding:20px 24px}
.cards{display:grid;grid-template-columns:repeat(3,1fr);gap:14px}
.card{background:#fff;border:1px solid #dde1e6;border-radius:8px;padding:12px;min-height:118px}
.card h3{margin:0 0 6px;font-size:16px}.card p{margin:0 0 8px;color:#556}.card button{padding:5px 12px;border:1px solid #2856c7;border-radius:5px;background:#eef3ff;color:#2856c7}
aside{display:flex;flex-direction:column;gap:14px}.panel{background:#fff;border:1px solid #dde1e6;border-radius:8px;padding:12px}
.carousel{position:relative;overflow:hidden;height:150px;border-radius:8px;background:#222}
.carousel .track{display:flex;height:100%;transition:transform .45s ease}.carousel .slide{flex:0 0 100%;display:flex;align-items:center;justify-content:center;color:#fff;font-size:22px}
iframe{border:1px solid #ccd;border-radius:6px;background:#fff}
.banner{position:fixed;left:24px;right:24px;bottom:16px;z-index:9;display:flex;gap:16px;align-items:center;padding:12px 16px;background:#18202c;color:#fff;border-radius:8px}
.banner button{padding:6px 14px;border-radius:5px;border:0;background:#fff;color:#18202c}
table{border-collapse:collapse;width:100%;background:#fff}td{border:1px solid #e3e6ea;padding:3px 6px}
.feed .item{background:#fff;border:1px solid #dde1e6;border-radius:6px;padding:8px;margin:8px 0}
.deep{padding:1px}
.dots{display:flex;gap:6px;margin-top:6px}.dots i{height:6px;width:6px;border-radius:3px;background:#bbc;transition:width .5s,background-color .5s}.dots i.on{width:28px;background:#2856c7}
.below{margin:1400px 24px 40px;font:15px ui-monospace,monospace}.below p{margin:4px 0}`;

function flags(url) {
  const q = new URL(url, 'http://x').searchParams;
  const n = (name, fallback = 0) => (q.has(name) ? Number(q.get(name) || fallback) : 0);
  return { nodes: n('nodes', 30000), depth: n('depth', 24), spinner: q.has('spinner'), pulse: q.has('pulse'), marquee: q.has('marquee'),
    ticker: n('ticker', 250), raf: q.has('raf'), carousel: n('carousel', 2000), canvas: q.has('canvas'), video: q.has('video'),
    iframes: q.has('iframes'), shadow: n('shadow', 200), banner: q.has('banner'), feed: n('feed', 1000), lazy: q.has('lazy'),
    scramble: n('scramble', 20), beacon: n('beacon', 150), dots: q.has('dots') };
}

function deepWrap(html, depth) {
  return depth ? `${'<div class="deep">'.repeat(depth)}${html}${'</div>'.repeat(depth)}` : html;
}

function page(url, childOrigin) {
  const f = flags(url);
  const cards = Array.from({ length: 12 }, (_, i) =>
    `<div class="card" data-target="${i}"><h3>Story ${i + 1}</h3><p>Short summary of article ${i + 1} for the picker fixture.</p><button>Read more</button></div>`).join('');
  // Extra visible DOM below the first screen: a long table, as in data-heavy
  // portals. Cells are real layout objects (not hidden), so hit-testing,
  // style and revision scans pay for them.
  const rows = Math.ceil(f.nodes / 9);
  const table = rows ? `<table>${Array.from({ length: rows }, (_, r) => `<tr><td>${r}</td><td>item ${r}</td><td><a href="#r${r}">open</a></td><td><span>${r * 7 % 97}</span></td></tr>`).join('')}</table>` : '';
  const shadowHosts = f.shadow ? `<div class="panel">${Array.from({ length: f.shadow }, (_, i) => `<x-chip data-i="${i}"></x-chip>`).join('')}</div>` : '';
  const frames = f.iframes ? `<div class="panel"><b>Embedded</b><br>
    <iframe title="same" src="/child/static" style="width:340px;height:90px"></iframe>
    <iframe title="ad" src="${childOrigin}/child/ad" style="width:340px;height:90px"></iframe>
    <iframe title="anim" src="${childOrigin}/child/anim" style="width:340px;height:60px"></iframe></div>` : '';
  const media = (f.canvas || f.video) ? `<div class="panel">${f.canvas ? '<canvas id="cv" width="340" height="90"></canvas>' : ''}${f.video ? '<video id="vd" width="340" height="90" muted autoplay playsinline></video>' : ''}</div>` : '';
  const carousel = f.carousel ? `<div class="carousel"><div class="track">${['Breaking', 'Markets', 'Sports', 'Weather'].map(s => `<div class="slide">${s}</div>`).join('')}</div></div>${f.dots ? '<div class="dots"><i class="on"></i><i></i><i></i><i></i></div>' : ''}` : '';
  // Text that never rests, far below the first screen: a scrambling headline
  // cursor and a typewriter (as on some AI product home pages).
  const below = f.scramble ? '<div class="below"><p>Section <span id="scr">________</span></p><p id="typing"></p></div>' : '';
  const html = `<!doctype html><html lang="en"><head><meta charset="utf-8"><title>Complex fixture</title><style>${css}</style></head><body>
<header><span class="logo">Portal</span><nav><a href="#a">News</a><a href="#b">Markets</a><a href="#c">Sport</a></nav>
${f.spinner ? '<span class="spinner" title="loading"></span>' : ''}${f.pulse ? '<span class="pulse">LIVE</span>' : ''}
${f.marquee ? '<div class="marquee"><span>Headline ticker scrolling across the header</span></div>' : ''}
${f.ticker ? '<span id="clock">00:00:00.0</span>' : ''}${f.raf ? '<div id="bar" style="width:120px;height:6px;background:#2856c7;transform-origin:left"></div>' : ''}</header>
<main><section>${deepWrap(`<div class="cards">${cards}</div>`, f.depth)}<div class="feed" id="feed"></div>${table}</section>
<aside>${carousel}${frames}${media}${shadowHosts}<div class="panel"><b>Most read</b><ol>${Array.from({ length: 8 }, (_, i) => `<li><a href="#m${i}">Popular item ${i + 1}</a></li>`).join('')}</ol></div></aside></main>
${below}${f.banner ? '<div class="banner"><span>We use cookies for this fixture.</span><button>Accept</button><button>Settings</button></div>' : ''}
<script>
${f.shadow ? `customElements.define('x-chip', class extends HTMLElement { connectedCallback(){ if(this.shadowRoot) return; const r=this.attachShadow({mode:'open'}); r.innerHTML='<style>b{display:inline-block;margin:2px;padding:1px 6px;border:1px solid #bbc;border-radius:8px;font-size:11px}</style><b>#'+this.dataset.i+'</b>'; } });` : ''}
${f.ticker ? `const clock=document.getElementById('clock');setInterval(()=>{const d=new Date();clock.textContent=d.toISOString().slice(11,21)},${f.ticker});` : ''}
${f.raf ? `const bar=document.getElementById('bar');(function tick(t){bar.style.transform='scaleX('+(0.2+0.8*Math.abs(Math.sin(t/700)))+')';requestAnimationFrame(tick)})(0);` : ''}
${f.carousel ? `const track=document.querySelector('.track');let slide=0;setInterval(()=>{slide=(slide+1)%4;track.style.transform='translateX('+(-100*slide)+'%)';document.querySelectorAll('.dots i').forEach((d,i)=>d.classList.toggle('on',i===slide))},${f.carousel});` : ''}
${f.scramble ? `const scr=document.getElementById('scr'),typing=document.getElementById('typing'),glyphs='<>/*~^#%&_';let typed=0;setInterval(()=>{scr.textContent=Array.from({length:8},()=>glyphs[Math.random()*glyphs.length|0]).join('')},${f.scramble});setInterval(()=>{typed=(typed+1)%48;typing.textContent='Agent: '+'thinking about the next step '.repeat(2).slice(0,typed)},${f.scramble * 3});` : ''}
${f.beacon ? `const cardsAll=[...document.querySelectorAll('.card')];let beacons=0;setInterval(()=>{const c=cardsAll[beacons%cardsAll.length];c.setAttribute('data-spm-anchor-id','fixture.'+(++beacons));c.setAttribute('data-aplus-ae',String(beacons))},${f.beacon});` : ''}
${f.canvas || f.video ? `const cv=document.getElementById('cv')||Object.assign(document.createElement('canvas'),{width:340,height:90});const g=cv.getContext('2d');(function draw(t){g.fillStyle='#123';g.fillRect(0,0,340,90);g.fillStyle='#fc3';g.fillRect((t/5)%340,30,40,30);requestAnimationFrame(draw)})(0);` : ''}
${f.video ? `const vd=document.getElementById('vd');vd.srcObject=cv.captureStream(30);vd.play().catch(()=>{});` : ''}
${f.feed ? `const feed=document.getElementById('feed');let posts=0;setInterval(()=>{const d=document.createElement('div');d.className='item';d.textContent='Live update '+(++posts);feed.append(d);if(feed.children.length>30)feed.firstChild.remove()},${f.feed});` : ''}
${f.lazy ? `setInterval(()=>{const i=new Image(8,8);i.src='/pixel.svg?'+Math.random();document.getElementById('feed').append(i)},1500);` : ''}
</script></body></html>`;
  return html;
}

const childPages = {
  '/child/static': '<!doctype html><style>body{margin:6px;font:13px system-ui}</style><b>Same-origin widget</b><p>Static embedded content</p>',
  '/child/ad': '<!doctype html><style>body{margin:6px;font:13px system-ui;background:#fff8e1}</style><b>Advertisement</b> <span id="n">0</span><div id="box" style="width:60px;height:10px;background:#f90"></div><script>let n=0;setInterval(()=>{document.getElementById("n").textContent=++n;document.getElementById("box").style.width=(20+n%60)+"px"},200);</script>',
  '/child/anim': '<!doctype html><style>body{margin:6px;font:13px system-ui}i{display:inline-block;width:14px;height:14px;background:#2856c7;animation:spin 1s linear infinite}@keyframes spin{to{transform:rotate(360deg)}}</style><i></i> embedded animation',
};

export const scenarios = {
  plain: '',
  big: 'nodes=30000',
  deep: 'depth=60',
  spinner: 'spinner',
  marquee: 'marquee',
  ticker: 'ticker=250',
  raf: 'raf',
  carousel: 'carousel=2000',
  media: 'canvas&video',
  iframes: 'iframes',
  shadow: 'shadow=200',
  banner: 'banner',
  feed: 'feed=1000',
  portal: 'nodes=30000&depth=24&spinner&pulse&marquee&ticker=250&raf&carousel=2000&canvas&video&iframes&shadow=200&banner&feed=1000&lazy',
  // Like the 千问 home page: text that never rests far below the first
  // screen, analytics attributes written on cards, a carousel whose current
  // dot grows (a width transition). Nothing changes near most targets.
  churn: 'scramble=20&beacon=150&carousel=3000&dots',
};

export async function startFixtures() {
  let childOrigin = '';
  const handler = (req, res) => {
    res.setHeader('Cache-Control', 'no-store');
    const path = new URL(req.url, 'http://x').pathname;
    if (path === '/pixel.svg') { res.setHeader('Content-Type', 'image/svg+xml'); res.end('<svg xmlns="http://www.w3.org/2000/svg" width="8" height="8"><rect width="8" height="8" fill="#9ab"/></svg>'); return; }
    res.setHeader('Content-Type', 'text/html; charset=utf-8');
    if (childPages[path]) { res.end(childPages[path]); return; }
    if (path === '/page') { res.end(page(req.url, childOrigin)); return; }
    res.writeHead(404).end();
  };
  // Loopback only. "localhost" may resolve to ::1 first, so the second
  // (cross-origin) host name is served on both loopback families.
  const v4 = http.createServer(handler), v6 = http.createServer(handler);
  await new Promise((resolve, reject) => { v4.once('error', reject); v4.listen(0, '127.0.0.1', resolve); });
  const port = v4.address().port;
  await new Promise(resolve => { v6.once('error', resolve); v6.listen(port, '::1', resolve); });
  childOrigin = `http://localhost:${port}`;
  const close = async server => { if (!server.listening) return; server.closeAllConnections(); await new Promise(resolve => server.close(resolve)); };
  return {
    origin: `http://127.0.0.1:${port}`,
    url: name => `http://127.0.0.1:${port}/page?${scenarios[name] ?? name}`,
    async close() { await close(v4); await close(v6); },
  };
}
