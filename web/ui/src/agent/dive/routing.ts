import { diveIntent, type DiveIntent } from "./intent";
import { clickAndInspectGoal, targetClarification } from "./clarification";
import { windowPlan } from "./windowCommands";
import { missingOpenVerb, openingCheck, scopedOpen, shortOpenName } from "./openRequest";

export type DiveRoute = DiveIntent | { kind: "ask"; text: string } | { kind: "quiet" } | { kind: "target" } | { kind: "openTarget"; verb: string };

// An ASR question can arrive without a question mark. Check questions about
// controls before interpreting the controls themselves.
function question(text: string) {
  return /\?|[吗嗎呢]$|怎么|怎麼|如何|什么|什麼|多少|多久|哪里|哪裡|哪个|哪個|哪些|几[个秒分步号]|等于几|几时|幾時|是不是|会不会|會不會|能不能|有没有|有沒有|好不好|要不要|意思|是否/u.test(text)
    || /^(?:请问|請問|我想问|想问|(?:what|why|when|where|who|which|how|can|could|would|should|is|are|was|did|do|does|will)\b)/i.test(text);
}

const quiet = /^(?:打住|(?:停止|暂停|暫停|别|別|不要|别再|別再|不要再)(?:说话|說話|说|說|播报|播報|朗读|朗讀|念|读|讀)了?|(?:stop|pause) (?:talking|speaking|reading|playback)|be quiet)$/i;
const chat = /^(?:你好|您好|嗨|哈喽|聊聊|说说|说一下|告诉我|解释|解釋|介绍一下|讲讲|讨论|分析一下|你觉得|你認為|你认为|刚才|剛才|那刚才|继续说|继续讲|(?:hi|hello|hey|explain|tell me|discuss|describe|what about|go on)\b)/i;
const desktopAction = /^(?:新建|创建|建立|查看|只观察|观察|截屏|截图|读取|读出|打开|打開|启动|啟動|点击|點擊|[点點]一[下次]|单击|單擊|双击|雙擊|右击|按下|输入|輸入|填写|填寫|切换|切換|切到|滚动|滾動|翻页|翻頁|选中|選中|拖动|拖動|关闭|關閉|保存|复制|複製|粘贴|貼上|播放|搜索|搜尋|查找|访问|訪問|移动鼠标|(?:create|open|launch|click|double-click|press|type|enter|fill|switch to|scroll|select|drag|close|save|copy|paste|play|search for|navigate to)\b)/i;
const observation = /桌面|屏幕|螢幕|画面|畫面|窗口|視窗|前台|电脑上|電腦上|任务栏|工作列|当前页面|目前頁面|这台电脑|這台電腦|(?:开着|開著|运行中|運行中|打开的|打開的).*(?:应用|應用|软件|軟體|程序)|\b(?:screen|desktop|foreground|window|taskbar|running apps|open apps)\b/i;

// A named window in a refusal or a discussion must not trigger the idle
// desktop fallback either. Keep this scoped to one spoken clause.
const discussClose = /(?:你觉得|你认为|你以为|讨论|翻译|比如|要是|不是让|不是说|不该|(?<!分)别|不要|不用|不必|无需|请勿|不许|禁止)[^,。;?!]{0,40}(?:最小化|[关關](?=[闭閉掉上完好了没]|窗口|页面|程序|应用|它|这|那|$))/u;
function discussion(text: string) {
  return discussClose.test(text) || /[“”「」『』«»"`]|假如|如果|如何|怎么|怎样|为什么|一般|通常|理论上|用途|作用|区别|功能|原理|优点|风险|有什么用|什么意思|什么是|解释|别看|不要|不用|无需|不想|是否可以|能否恢复|能恢复|\b(?:how (?!many)|why|usually|typically|would|should|if|explain|example|don't|never)\b/i.test(text);
}

// Only a concrete local object plus a request for its current contents
// warrants a fresh desktop observation. A noun alone is not permission to
// inspect it. Keep the original words intact for the desktop worker.
function contentsQuestion(text: string) {
  const location = /回收站|資源回收筒|垃圾桶|废纸篓|廢紙簍|文件夹|資料夾|目录|目錄|[a-z]\s*[盘盤]|下载列表|下载记录|最近文件|\b(?:recycle bin|trash|folder|directory|downloads)\b/i;
  if (discussion(text)) return false;
  // Also accept an explicit local drive without treating arbitrary colons
  // (URLs, prose and code) as a request to inspect this computer.
  if (/^(?:(?:请|你|帮我|看看|看一下|查看|检查)[,。 ]*)*[a-z]\s*:\s*(?:里|裡|里面)?有(?:什么|什麼|啥|哪些|多少)(?:内容|文件|文件夹|项目)?[?？]?$/i.test(text) ||
      /^(?:please )?what(?:'s| is) (?:in|on) (?:the )?(?:drive [a-z]:?|[a-z](?: drive|:))(?: root)?\??$/i.test(text)) return true;
  if (!location.test(text)) return false;
  if (/^(?:(?:哦|嗯|那|就是|请|能不能|可以|能|你|麻烦|帮我|先|再)[,\s]*)*(?:看|瞧|查看|检查|核对|数数)|\b(?:look at|check|inspect)\b/i.test(text) ||
      /(?:多少|几)(?:个)?(?:项|条|文件|东西)|项目总数|条目数/.test(text)) return true;
  const inventory = /有(?:什么|什麼|啥|哪些|多少|几|没)|是否有|还剩几|多少个文件|几个文件|是空的|为空|空了|(?:里面|里边|里|裡|内|中|下)的?(?:内容|文件列表|项目列表)|(?:什么|哪些|多少|几个)(?:文件|项目|东西).*在/;
  const english = /\b(?:what(?:'s| is| files)?|which files|how many files)\b.*\b(?:in|inside|contains?|holds?)\b|\b(?:is|are)\b.*\bempty\b/i;
  return inventory.test(text) || english.test(text);
}

// A question about the visible outcome of an action never authorizes
// performing it again. Require a completed action or a present-state
// question. Exclude tutorials, quoted commands and hypothetical cases.
const desktopObject = /应用|软件|管理器|文件|文件夹|界面|页面|程序|网页|对话框|标签页|浏览器|[a-z]\s*[盘盤]|\b(?:apps?|folders?|files?|tab|program|page|dialog|manager)\b/i;

// Inventory requests can mention multiple kinds of open items. A whole
// read-only clause is required: opening a folder or clicking then checking
// it must keep its own scope. No app name or file path is an inventory cue.
function inventoryQuestion(text: string) {
  if (text.length > 180) return false;
  const body = text.replace(/[。.!?\s]+$/u, "");
  if (/\b(?:folders?|windows?|tabs?)\b/i.test(body)) {
    const query = body.replace(/^(?:please |(?:can|could|would) you (?:please )?)/i, "");
    if (!/^(?:what|which|how many|count|list|show|tell|read|check|name|give|provide)\b/i.test(query) ||
        !/\bopen\b/i.test(query) || /^what is (?:a|an)\b/i.test(query)) return false;
    // Keep 'open' as an adjective or predicate. Reject free-form tails.
    return !query.replace(/\b(?:what|which|how|many|count|list|show|tell|read|check|name|give|provide|a|number|titles?|names?|of|me|my|the|this|on|in|all|is|are|i|do|have|currently|now|right|current|open|folders?|windows?|tabs?|and|or|desktop|virtual|including|minimized|covered|hidden|please)\b/gi, "")
      .replace(/[\s,&/]+/g, "");
  }

  const subjects = /文件夹|文件夾|資料夾|窗口|[视視]窗|标签页?|標籤頁?|分頁/gu;
  const opened = /已[经經]?打?[开開]了?|打?[开開](?:了|[着著]|的)/gu;
  const request = /哪些|哪?[几幾]|多少|什么|什麼|名字|名[称稱]?|[标標][题題]|[数數]量|清[单單]|列表|看一下|看下|看看|查看|检查|檢查|查一下|确认一下|核对一下|列[出举舉]|列一下|[显顯]示|告诉我|告訴我|[读讀]出|[数數]一[数數下]/gu;
  const modifiers = /帮我|幫我|请问|請問|麻烦|麻煩|能否|能不能|可以|目前|现在|現在|当前|當前|虚拟桌面|虛擬桌面|桌面|电脑|電腦|总共|一共|分别|所有|全部|以及|包括|包含|被?遮[挡擋住]|最小化的|[请請你您我啊嗯呃那这這台上下还還都是的有个個扇和与與及或吗嗎呢吧,、/]/gu;
  const zh = body.replace(/\s/g, "");
  if (!subjects.test(zh) || !opened.test(zh) || !request.test(zh)) return false;
  return !zh.replace(subjects, "").replace(opened, "").replace(request, "").replace(modifiers, "");
}

// Spoken questions often omit the subject and put the question marker
// before the verb. Match a whole state or count, in either word order.
// "打开几个文件夹" is still a command; "打开了几个文件夹" asks for evidence.
function openStateQuestion(zh: string, marked: boolean) {
  const clause = zh.replace(/\s/g, "")
    .replace(/^(?:请|麻烦)?(?:你)?(?:帮我)?(?:看一下|看看|看下|查看一下|检查一下|查一下|确认一下|核对一下),?/u, "")
    .replace(/^(?:你|您|我)?(?:目前|现在|現在|当前|當前)?(?:桌面上?|屏幕上|电脑上|電腦上)?,?/u, "");
  if (!marked && !/是不是|是否|有[没沒]有|(?<!好)[几幾]|多少|哪些|[吗嗎呢么]$|多不多/u.test(clause)) return false;
  const subject = clause.replace(/(?:对吗|对吧|是吧|[吗嗎呢么]|多不多|是不是很多|有哪些|有(?:多少|[几幾])[个個]?)$/u, "")
    .replace(/^(?:是不是|是否|有[没沒]有)?(?:已[经經]|还|還)?/u, "");
  const before = /^(?:打?[开開](?:了|[着著]的?|的)|启动了|啟動了)/u;
  const after = /(?:是不是|是否|是)?(?:还|還|已[经經]|都)?(?:打?[开開](?:了|[着著]的?|的)|启动了|啟動了)$/u;
  const object = before.test(subject) ? subject.replace(before, "")
    : after.test(subject) ? subject.replace(after, "").replace(/^有/u, "") : "";
  const noun = object.replace(/^[这這那]?(?:多少|哪?[几幾]|哪些|好多|很多|好几|不少|这么多|這麼多|那么多|一堆|所有|全部|[一二三四五六七八九十两兩\d]{1,3})?[个個扇些的]?/u, "");
  return /^(?:文件夹|資料夾|文件|窗口|視窗|应用|應用|软件|軟體|程序|页面|网页|标签页|分頁|浏览器|对话框)(?:窗口|視窗)?$/u.test(noun);
}

// A short spoken result can omit both the target and punctuation. Only
// accept a desktop noun or a reference to the recent task, never arbitrary
// subjects such as a light, or an imperative like “都关掉吧”.
function closeConfirmation(zh: string, marked: boolean) {
  const match = /^([^,。;?!]{0,48}?)([关關][闭閉掉上]?(?:完|好)?)(了?)(?:它们?)?([没沒]有?|吗|嗎|么|呢|是吗|是吧|对吗|对吧|没错吧|吧)?[呀啊]?$/u.exec(zh.replace(/\s/g, ""));
  if (!match) return;
  const [, lead, verb, past, tag] = match;
  const subject = lead.replace(/^(?:你|您|刚刚|刚才|现在|已经|是不是|有没有|是否|把|将|帮我|给我){0,8}/u, "")
    .replace(/(?:已经|是否|有没有|是不是|全部|全|都){0,4}$/u, "");
  const reference = /^(?:它们?|[这那]?(?:些|俩|[一二两三四五六七八九十\d]{0,2}个)?)?$/u;
  if (!reference.test(subject) && !observation.test(subject) && !desktopObject.test(subject)) return false;
  const complete = /完|好/.test(verb) || /已经/.test(lead);
  if (/^吧$/u.test(tag ?? "")) return complete && !!past;
  if (/有没有|是不是|是否/.test(lead) || /^[没沒]/.test(tag ?? "")) return true;
  return (!!past || complete) && (!!tag || marked);
}

export function viewConfirmation(raw: string, recentView = true) {
  const text = raw.normalize("NFKC").toLowerCase().trim().replace(/\s+/g, " ");
  if (declineView.test(text)) return false;
  if (openingCheck(text)) return recentView;
  if (inventoryQuestion(text)) return true;
  if (discussion(text) ||
      /例如|假设|假設|解释|讲讲|意思|是不是应该|是不是可以|还是应该|你能|你会|要不要|可不可以|然后|接着|顺便|并且|再帮|再把|\b(?:could|can|will|then|and|please|suppose)\b/.test(text)) return false;
  const body = text.replace(/[。.!！?？,，、;；\s]+$/u, "");
  const zh = body.replace(/^(?:(?:嗯|呃|哦|啊|哎|诶|那|所以|请问|刚才|刚刚|方才|现在|目前)[, ]*)+/, "")
    .replace(/[, ]+(?=是吗|对吗|对吧|没错吧|是不是|是吧)/g, "");
  if (openStateQuestion(zh, text.endsWith("?")) ||
      /^(?:how many|which) (?:folders?|windows?|files?|tabs?|apps?|programs?) are (?:currently )?open(?: (?:now|right now))?$/i.test(body)) return true;
  if (!recentView && !observation.test(text) && !desktopObject.test(text)) return false;
  const closed = closeConfirmation(zh, text.endsWith("?"));
  if (closed !== undefined) return closed;
  const completed = /^(?:你|您)(?:刚刚|刚才|已经|是不是|是否|现在|刚|是){0,2}(?:打开|打開|关掉|關掉|关闭|關閉|切换到|切到|启动|啟動|最小化|最大化|选中|点开|点击)(?:了|的是|过)[^,。;?!]{0,60}$/u;
  const result = /^(?:你|您)?(?:刚才|刚刚|已经|现在|是不是|有没有)?(?:打开|关掉|关闭|切换到|切到|启动|点开|选中)[^,。;?!]{0,48}(?:是吗|对吗|对吧|是吧|了没|了没有|了吗|没错吧|好了吗)$/u;
  const state = /^[^,。;?!]{1,48}(?:打开|打開|启动|关闭|关掉|最小化|最大化|切换|选中|开着|开好)(?:了|着|好)?(?:吗|呢|没|没有|对吗|是吗|是吧)$/u;
  return result.test(zh) || state.test(zh) ||
    (completed.test(zh) && (question(text) || /(?:吧|没|没有)$/.test(zh))) ||
    /^(?:(?:did|have) you (?:just |already )?(?:open(?:ed)?|clos(?:e|ed)|launch(?:ed)?|switch(?:ed)? to|select(?:ed)?)\b|(?:is|are) .{1,60} (?:open|closed|visible|in front|selected)\b)/i.test(body);
}

// A deictic question needs a new frame. Never turn a generic quantity,
// a knowledge question or an old chat message into a desktop request.
export function viewFollowup(raw: string) {
  const text = raw.normalize("NFKC").trim().replace(/[。.!！?？,，、;；\s]+$/u, "");
  if (discussion(text)) return false;
  const body = text.replace(/^(?:(?:不,?对|哦|嗯|就是|那(?!里)|你|应该|请问|请|麻烦|帮我|能不能|可以|再|现在)[,\s]*)+/u, "");
  return /^(?:把[\p{L}\p{N} ]{1,24}?)?(?:全屏|放大|最大化)(?:后|了|再|重新|仔细|一下|去)*(?:看|读|查|数|核对|确认)(?:一下|下|看|清楚|数量|总数|底部|状态栏|里面|有|几项|多少项|吧|呢|吗)*$/u.test(body)
    || /^(?:这里|那里面|那里|里面|里边|其中|当前|这个列表|这个位置|它|刚才那个|列表里)?(?:具体|到底)?(?:总共|一共|还有|总计|共|显示)?(?:有|是|了)?(?:几|多少)(?:个)?(?:条目|项目|项|条|行|文件(?:或文件夹|和文件夹|夹)?|东西)?(?:呢|吗|啊|呀|了)?$/u.test(body) && !/^(?:几|多少)$/.test(body)
    || /^(?:里面|这里|列表里|其中)(?:的)?(?:条目|项目|文件)?(?:总数|数量)(?:是|有)?多少(?:个|项)?$/u.test(body)
    || /^(?:里面|这里|里边|其中|那里|列表里|它里面)(?:都)?有(?:什么|啥|哪些|没有)(?:东西|文件|项目|条目)?(?:呢|吗|啊)?$/u.test(body)
    || /^(?:重新|仔细|再)?(?:数一数|数一下|数数|核对一下数量|确认一下总数|看一下底部|看下状态栏)(?:吧|呢|吗)?$/u.test(body)
    || /^(?:how many (?:items|entries|files|folders)(?: are there| are in it)?|what(?:'s| is) (?:in it|inside)|count (?:them|again)|zoom in and (?:check|read|look) again)$/i.test(body);
}

function requestBody(text: string) {
  return text.replace(/^(?:(?:请你?|請你?|麻烦你?|麻煩你?|帮我|幫我|帮忙|幫忙|先|再|然后|然後|please\b)\s*)+/i, "");
}

const declineView = /(?:别|別|不用|请勿|不要|无需|不许|禁止)(?:再|去)?(?:看|读屏|截图|截屏|共享|查看|发送画面|发屏幕)|\b(?:do not|don't|never) (?:check|inspect|read|share|look at|capture)\b/i;
const surfaceDetail = /状态栏|狀態列|标题栏|进度条|左上角|左下角|右上角|右下角|当前列表|这个页面|这个界面|\b(?:status bar|progress bar|title bar|current page)\b/i;
const localMessage = /(?:这|那|当前|刚才|眼前)(?:条|个|段|行|块|里的)?(?:报错|错误|弹窗|警告|提示框|对话框|按钮|提示信息)|\b(?:this|that|current) (?:error|warning|dialog|popup|button)\b/i;
const readCue = /变化|变了|改变|动了|变动|刷新了|动吗|在动|在播放|播放中|显示|写着|读数|小字|数字|文字|内容|字样|颜色|提示|总数|几项|几条|几行|有哪些|有什么|看到|看见|看清|看屏幕|看桌面|放大|读出|读一下|念一下|\b(?:chang(?:ed|es)|number|count|items?|says?|showing|displayed|moving|playing|zoom|read|visible|text)\b/i;

// A live observation needs a visible referent. Keep progress requests,
// hypotheticals, knowledge questions and controls on their own lanes.
export function needsDesktopView(raw: string, recentView: boolean) {
  const text = raw.normalize("NFKC").trim().replace(/\s+/g, " ");
  if (declineView.test(text) || /[“”「」『』"]|假如|如果|举例|不想|什么是|是什么东西|有何用途|有什么用|\b(?:if|example|what is (?:a|an)|how (?:to|do i|can i))\b/i.test(text)) return false;
  if (localMessage.test(text) &&
      /写|显示|意思|内容|解释|读|看|提示|哪里|原因|怎么回事|\b(?:what|read|show|say|mean|explain)\b/i.test(text)) return true;
  if (viewConfirmation(text, recentView)) return true;
  if (discussion(text)) return false;
  if (viewFollowup(text)) return recentView;
  if (contentsQuestion(text)) return true;
  if (/^(?:你|您)?(?:现在|目前|刚才)?(?:能|可以)?看(?:到|得见|见)(?:了)?(?:什么|啥|哪些)|\bwhat (?:can|do) you see\b/i.test(text)) return true;
  if (observation.test(text) || surfaceDetail.test(text)) {
    return readCue.test(text) || /当前|现在|刚才|目前|这个|那个|哪里|哪个|看一下|看看|是什么|多少|哪些|能看|\b(?:current|what|which|where|see|look|inspect|check)\b/i.test(text);
  }
  if (!recentView) return false;
  const followup = requestBody(text).replace(/[。?!！\s]+$/u, "");
  return /^(?:那|你|现在|刚才|目前|和刚才比|跟刚才比)?[, ]*(?:还有|有没有|有|发生了)?(?:什么|哪些)?(?:变化|变了|在动)(?:了|没|吗|呢)?$|^what changed$/i.test(followup)
    || /^(?:放大|读出|读一下)?(?:看一下|看下|看看)?(?:这里|那里|左边|右边|底部|上面|下面|这行|这个|刚才|现在)?的?(?:小字|数字|读数|颜色|总数|文字)(?:是|有|写着?)?(?:多少|什么|几项|没|吗|呢)?$/u.test(followup);
}

export function openTargetReply(raw: string) {
  const text = raw.normalize("NFKC").trim();
  if (!question(text) && !discussion(text)) return shortOpenName(raw);
}

// The Studio resolver decides what people mean. Only local controls and
// a bare, unfinished verb need to be handled before a model request.
export function localDiveIntent(raw: string, hasTarget: boolean): DiveRoute {
  const intent = diveIntent(raw);
  if (intent.kind !== "start") return intent;
  const body = requestBody(raw.normalize("NFKC").trim().replace(/[。.!！,，、;；\s]+$/u, ""));
  if (quiet.test(body)) return { kind: "quiet" };
  const control = diveIntent(body);
  if (control.kind === "stop" || control.kind === "pause" || control.kind === "resume") return control;
  const verb = missingOpenVerb(raw);
  if (verb && !(hasTarget && /它|这个|那个|這個|那個|\b(?:this|that|it)\b/i.test(raw))) {
    return { kind: "openTarget", verb };
  }
  return intent;
}

/** Only route a final transcript or an explicitly submitted text message.
 * During execution conversation is the default. A new desktop instruction
 * remains distinct from a correction to the running goal. */
export function diveRoute(raw: string, inTask: boolean, continuing = false, recentView = false): DiveRoute {
  const text = raw.normalize("NFKC").trim().replace(/\s+/g, " ").replace(/[。.!！,，、;；\s]+$/u, "");
  const body = requestBody(text);
  const ask: DiveRoute = { kind: "ask", text: raw.trim() };
  if (!/[\p{L}\p{N}]/u.test(text)) return { kind: "unclear" };
  if (quiet.test(body)) return { kind: "quiet" };
  // Scope and replacement confirmation are enforced at dispatch, before
  // control can be sent. Never treat an imperative as a side conversation.
  if (windowPlan(raw)) return { kind: "start", text: raw.trim() };

  const intent = diveIntent(raw);
  const verb = intent.kind === "start" && missingOpenVerb(raw);
  if (verb) return { kind: "openTarget", verb };
  // The live Dive owns any pending request for a target. A location by
  // itself cannot start an unrelated control grant or replay a command.
  if (intent.kind === "start" && targetClarification(raw)) return ask;
  // An idle question needs a new desktop task. During execution a visual
  // question can inspect the same frame without steering or pausing.
  if (intent.kind === "start" && (declineView.test(text) || discussClose.test(text))) return ask;
  if (!inTask && intent.kind === "start" && clickAndInspectGoal(raw)) return intent;
  if (intent.kind === "start" && viewConfirmation(text)) {
    return !inTask && viewConfirmation(text, recentView) ? intent : ask;
  }
  if (intent.kind === "start") {
    const open = scopedOpen(raw);
    if (open === "command") {
      if (question(text) || /风险|用途|作用|原理|有什么用|理论上|通常|一般来说|\b(?:never|for example)\b/i.test(text)) return ask;
      return { kind: "start", text: raw.trim() };
    }
    if (open === "discussion") return ask;
  }
  if (intent.kind === "start" && needsDesktopView(text, inTask || recentView)) {
    if (!inTask) return intent;
    if (question(text) || !desktopAction.test(body) || /^(?:查看|读取|读出|观察|只观察)/.test(body)) return ask;
  }
  if (!inTask && intent.kind === "start") {
    if (/^(?:如何|怎样|怎樣|怎么|怎麼|什么是|什麼是|how (?:do i|can i|to) |what is (?:a|an) )/i.test(body)) return ask;
    const polite = text.replace(/^(?:可以|能不能|能否|能|(?:can|could|would) you\s+)/i, "");
    if (/^(?:看一下|看下|看看|查看一下|瞧一下)(?:吗|吧)?[?？]?$/.test(requestBody(polite.replace(/^(?:你|您)(?=帮我|幫我)/, "")))) return { kind: "target" };
    if (viewFollowup(text)) return recentView ? intent : ask;
    if (contentsQuestion(text)) return intent;
    if (discussion(text) && (question(text) || chat.test(body))) return ask;
    if (observation.test(text) || (polite !== text && desktopAction.test(requestBody(polite)))) return intent;
  }
  if (question(text) || chat.test(body)) return ask;
  if (intent.kind !== "start") return intent;
  if (body !== text) {
    const direct = diveIntent(body);
    if (direct.kind !== "start") return direct;
  }
  if (desktopAction.test(body)) return intent;
  if (inTask || continuing) return ask;
  return intent;
}
