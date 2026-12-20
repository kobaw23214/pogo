// These predicates only describe the language of a follow-up. The caller
// binds it to an accepted user goal and a specific Dive, never to a phrase
// found on screen or to the contents of an assistant message.
const quoted = /["“”‘’«»「」『』《》`]|(?:^|\s)'|'(?:\s|$)/u;
const position = /^(?:最?(?:[左右](?:上|下)?(?:角|边|邊|侧|側|面|手|方)|[上下](?:边|邊|面|方|侧|側)|[左右][上下]|前面|后面|旁边|旁邊|中间|中間|中央|顶部|底部|末尾)|正[上下左右]方|第[一二三四五六七八九十两兩\d]{1,3}(?:个|個|行|列|排|项|項|栏|张|格|枚))/u;
const item = /^(?:任务栏|工作列|工具栏|搜索框|搜尋框|搜索栏|输入框|地址栏|菜单栏|侧边栏|导航栏|标题栏|状态栏|桌面|屏幕|螢幕|画面|窗口|視窗|界面|面板|列表|文件夹|資料夾|文件|目录|图标|圖示|按钮|按鈕|标签页?|分頁|选项卡|菜单|选单|应用|程序|快捷方式|箭头|方块|圆圈|圆形|小图标|那一个|[这這那][个個])/u;
const descriptor = /^(?:的|在|最|一[个個]|紧挨着|靠近|靠|从|往|数起|数|样子|形状|小|大|[红黄蓝绿橙紫灰白黑粉金銀银]色?)/u;

// Bounded token parsing keeps arbitrary verbs, labels and subsequent
// instructions out of a continuation. Unknown phrasing fails closed.
function description(rest: string, extra?: RegExp) {
  let located = false, named = false;
  while (rest) {
    const where = position.exec(rest);
    const what = item.exec(rest);
    const token = where || what || descriptor.exec(rest) || extra?.exec(rest);
    if (!token) return;
    if (where) located = true;
    if (what) named = true;
    rest = rest.slice(token[0].length);
  }
  return { located, named };
}

// Match a whole description, not a spatial word embedded in a new
// instruction. In particular “不是不是” is often an ASR restart, not 是不是.
export function targetClarification(raw: string): string | undefined {
  if (raw.length > 120 || quoted.test(raw) || /[\p{Cc}\p{Cf}]/u.test(raw)) return;
  const text = raw.normalize("NFKC").trim().replace(/[。.!]+$/u, "");
  if (/^[a-z ,\d'-]+$/i.test(text)) {
    const target = text.replace(/^(?:no, *|(?:um|uh|sorry|i mean|i meant|it is|it's)[, ]+)+/i, "");
    if (!/\b(?:left|right|top|bottom|middle|center|next to|beside|above|below|first|second|third|\d+(?:st|nd|rd|th))\b/i.test(target)) return;
    if (/\S/.test(target.replace(/\b(?:the|a|an|at|on|from|of|in|to|just|one|left|right|top|bottom|middle|center|next|beside|above|below|first|second|third|\d+(?:st|nd|rd|th)|corner|side|row|column|red|green|blue|yellow|black|white|folder|window|icon|tab|button|menu|toolbar|taskbar|search|bar|box|field|screen|desktop)\b/gi, "").replace(/-/g, ""))) return;
    return target;
  }
  const target = text.replace(/\s/g, "")
    .replace(/^(?:(?:嗯|呃|哦|啊|哎|不对|不對|不是(?=,|不是|是|我指的|我说的)|点错了|看错了|说错了),*)+/u, "")
    .replace(/^(?:我说的|我指的|我的意思|指的|它)?(?:就是|是在|是|在)?,?/u, "")
    .replace(/([左右上下])\1(?=[边邊侧側方角])/gu, "$1");
  return description(target)?.located ? target : undefined;
}

const click = /(?:[点點][击擊]|[单單][击擊])(?:一下|一次)?|[点點](?:一下|一次|开|開)/u;
const courtesy = /^(?:,|嗯|呃|哦|啊|就是|请|請|麻烦|幫我|帮我|你|您|帮忙|先|把|给我|它|被?(?:折叠|收起|挡住|隐藏)(?:起来)?了?|看一下|看看|看下)/u;
const inspect = /(?:然后|接着|并)?(?:再)?(?:帮我)?(?:看一下|看下|看看|查看|检查|读一下|读出|瞧一?下|告诉我)/u;
const detail = /^(?:,|看一下|看看|有哪些|哪些|[这那哪]?几个|多少|有|是|了|什么|哪|打开[了的着]|开着|显示|出来|出现|里面|其中|里|它|条目|项目|选项|内容|结果|详细信息|变化|情况|数字|数量|总数|名字|名称|文字|吧|呀|啊)/u;

// Only a narrow navigation/inspection request is eligible for a corrected
// click. A different operation needs its own explicit instruction.
export function clickAndInspectGoal(raw: string): boolean {
  if (!raw || raw.length > 512 || quoted.test(raw)) return false;
  const body = raw.normalize("NFKC").trim().toLowerCase();
  const text = body.replace(/[。.!?]+$/u, "");
  if (/[?;。!\p{Cc}\p{Cf}]/u.test(text)) return false;
  if (/\bclick\b/.test(text)) {
    const [action, result, ...more] = text.split(/,? (?:and (?:then )?|then )?(?:look at|inspect|check|see|read|tell me)\b/);
    if (more.length || !/^(?:please )?(?:single[- ])?click (?:on )?(?:the |that |this )?(?:(?:left|right|top|bottom|middle|first|second|third|folder|menu|blue|red|yellow)[ -])*(?:icon|folder|menu|tab|window|it)(?: once)?$/.test(action)) return false;
    if (result === undefined) return !body.endsWith("?") && !action.endsWith(" it");
    return /^(?: (?:the|its|it|what|which|how|many|is|are|open|opens|appears|shows|there|inside|in|contents|list|files|tabs|folders|windows|options|menu|results))*$/.test(result);
  }
  // A repeated spoken reference to the same object may be transcribed as
  // 他 or 它. Match this only in a directive immediately before the click.
  const parts = text.replace(/\s/g, "").replace(/吧$/u, "")
    .replace(/(帮我(?:看一下|看看|看下)?,?)他(?=[点點](?:一下|一次))/u, "$1").split(click);
  if (parts.length !== 2) return false;
  const [target, result, ...more] = parts[1].split(inspect);
  if (more.length) return false;
  const leading = description(parts[0], courtesy);
  const trailing = description(target, /^(?:,|它)/u);
  if (!leading || !trailing) return false;
  if (result !== undefined) return !!description(result, detail);
  return !body.endsWith("?") && (leading.named || trailing.named) && /(?:窗口|文件夹|菜单|标签|图标|选项卡|工具栏|列表|資料夾|視窗|圖示|分頁)/u.test(text);
}

// This only narrows the budget of an already routed command. An arbitrary
// named target may need one click without being eligible for continuation.
export function singleClickBudget(raw: string): boolean {
  if (clickAndInspectGoal(raw)) return true;
  const text = raw.normalize("NFKC").trim().replace(/[。.!]+$/u, "");
  if (/[?;。!]|双击|雙擊|两次|两下|连续|多个|分别|依次|每个|全部|所有|右击|右键|右鍵|长按|拖动|\b(?:double|right|multiple|twice|all|each)[ -]click\b/iu.test(text)) return false;
  if (/^(?:please )?(?:single[- ])?click (?:on )?[^,;]+/i.test(text)) {
    return !/\b(?:twice|times|all|each|then|and)\b|,/i.test(text) && text.match(/\bclick\b/gi)?.length === 1;
  }
  const pieces = text.replace(/\s/g, "").split(click);
  if (pieces.length !== 2 || !/^(?:(?:嗯|呃|啊|哦|请|你|帮我|麻烦|给我|先|现在|把|就|只),?)*$/u.test(pieces[0])) return false;
  return !/[,、]|然后|再|接着|并且|按下|输入|粘贴|复制|关闭|启动|拖动/u.test(pieces[1]);
}
