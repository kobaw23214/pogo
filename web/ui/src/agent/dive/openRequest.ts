// Only complete, direct requests can be sent for desktop work. Parsing is
// local and does not substitute a product or domain for an ASR transcript.
function phrase(raw: string) {
  return raw.normalize("NFKC").trim().replace(/\s+/g, " ")
    .replace(/^(?:(?:嗯+|啊+|哦+|呃+|哎|诶|麻烦你?|请你?|你?[幫帮]我|你能不能|你能|能不能|能否|可以|你可以|你先|直接|先)[, ]*)+/u, "")
    .replace(/[。.!\s]+$/u, "");
}

export function missingOpenVerb(raw: string) {
  const text = phrase(raw);
  const zh = /^(打开|打開|启动|啟動|点开|點開)(?:一下|下)?(?:那个|这个|那個|這個|它)?(?:吧|呀|吗|嗎)?\??$/u.exec(text.replace(/\s/g, ""));
  if (zh) return zh[1];
  const scoped = /^((?:在|用|通过|使用)[\p{L}\p{N} ._+()\-]{1,48}?(?:打开|打開|访问|訪問))(?:一下|下)?(?:吧|呀)?$/u.exec(text);
  if (scoped && !/[别没不禁勿说]/u.test(text)) return scoped[1];
  const en = /^(?:(?:can|could|would) you )?(?:please )?(open|launch)(?: it| this| that)?\??$/i.exec(text);
  if (en) return en[1] + " ";
}

// A scoped action starts with the container rather than the verb.
// Reject discussion, past tense, negation, quotation and multiple clauses.
// The original utterance, not these captures, goes to the desktop worker.
export function scopedOpen(raw: string): "command" | "discussion" | undefined {
  const text = phrase(raw);
  if (!/(?:打开|打開|访问|訪問|进入|進入|\bopen\b)/i.test(text)) return;
  // Don't consume a different action or an inventory question just
  // because its object mentions "open", e.g. a list of open windows.
  if (/^(?:打开|打開|访问|訪問|进入|進入|open\b)/i.test(text)) return;
  if (/[“”‘’「」『』"`]|不要|不用|无需|别|別|勿|不想|不许|禁止|不需要|没有|如果|假设|假如|例如|比如|要是|翻译|解释|讨论|教程|能否恢复|怎么|如何|为什么|是否|是不是|要不要|会不会|什么意思|意思是|我说|你说|^(?:刚才|曾经|昨天)|\b(?:don't|do not|why|if|explain|should|would|instead)\b/iu.test(text)) return "discussion";
  const scoped = /^(?:在|用|使用|通过|通過|从|從)\s*([\p{L}\p{N} ._+()\-]{1,52}?)(?:里|裡|中|上)?[, ]*(?:帮我|幫我|请|再)?(?:打开|打開|访问|訪問|进入|進入)(.+)$/u.exec(text);
  const named = /^(?:(?:那个|那個|这个|這個|就是|是)\s*)?([\p{L}\p{N} ._+()\-]{1,48}(?:浏览器|瀏覽器|应用|應用|软件|軟體|程序|管理器|编辑器|查看器|播放器|客户端|客戶端|窗口|視窗|页面|页面里|工具|App)|(?:那个|这个)[\p{L}\p{N} ._+()\-]{1,40})[, ]*(?:然后|然後|再|接着|接著)(?:帮我|幫我)?(?:打开|打開|访问|訪問|进入|進入)(.+)$/iu.exec(text);
  const english = /^(?:please )?(?:in|using|with) ([\p{L}\p{N} ._+()\-]{1,52}?)[, ]+open (.+)$/iu.exec(text);
  const match = scoped || named || english;
  if (!match) return;
  const [, app, target] = match;
  if (!app.trim() || !target.trim() || /[否不沒没禁]|不能|无法|拒绝|防止|阻止|避免/.test(app) || /[?;。,]|[吗嗎呢]|会怎样|会怎么样|是什么|能不能|方便吗|是指|的时候|说|告诉|讲|并且|然后|接着|[请請]?勿|(?:不|别|別|没|無|未|想|要|能|可以|应该|会)$|\b(?:could|can|may|will|said|say|then|and)\b/i.test(app) ||
      /^(?:了|过|的是|着)|[?;。,]|[吗嗎呢]$|会怎样|会怎么样|是什么|时候|要多久|然后|并且|接着|\b(?:then|and)\b/i.test(target)) return "discussion";
  return "command";
}

export function isOpeningGoal(raw: string) {
  return /^(?:打开|打開|启动|啟動|点开|點開|访问|訪問|进入|進入|(?:please )?(?:open|launch)\b)/i.test(phrase(raw)) ||
    scopedOpen(raw) === "command";
}

// A short, explicitly named object may complete a locally held "open"
// request. Never treat a reply like "yes", a control, or arbitrary chat as
// an application name. A fresh complete command takes its own path.
export function shortOpenName(raw: string): string | undefined {
  const text = phrase(raw);
  if (/[?;!。]|[我你不没未别勿]|取消|退出|暂停|继续|停止|如果|为何|怎么|讨论|喜欢|看到|看见|关闭|删除|输入|点击|打开|改为|发送|解释|翻译|启动|访问|然后|\b(?:stop|cancel|don't|please|why|open|launch)\b/iu.test(text)) return;
  if (/^(?:就是|是|那个|这个)?[\p{L}\p{N} ._+\-]{0,42}(?:浏览器|瀏覽器|文件管理器|编辑器|播放器|应用程序|客户端|查看器|文件夹|資料夾|网站|軟體|软件|应用|网页|文档|图标)$/u.test(text) ||
      /^(?:那个|这个|就是|是)\s*[A-Za-z][A-Za-z0-9 ._+\-]{0,45}$/u.test(text))
    return text;
}

// An ASR pause may add another sentence to a yes/no verification. Allow
// only a perception report as the tail. A new imperative is not a reply.
export function openingCheck(raw: string) {
  const text = phrase(raw);
  return /^(?:那|现在|刚才)?(?:你|您)?(?:刚才|已经|现在)?(?:打开|打開|启动|啟動|点开|點開)(?:好了|了|好)(?:吗|嗎|么|沒|没|没有|沒有|吧|对吗|是吗|\?)(?:[?。,]*(?:我(?:这边|这里)?|屏幕上|畫面上|画面上)?(?:还|都|还是)?(?:没|沒有|没能|没有)(?:看见|看到|看見|显示|顯示)(?:啊|呀|呢|它)?)?\??$/u.test(text.replace(/\s/g, "")) ||
    /^(?:did you open it|is it open|has it opened|have you opened it)[?,. ]+i (?:can't|cannot|didn't|don't) see it\??$/i.test(text);
}
