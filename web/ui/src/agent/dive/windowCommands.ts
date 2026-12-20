// Closed, language-independent values shared with the desktop planner. Only
// a whole, unqualified request or an explicit button can choose one of them.
export const windowCommands = {
  closeFolders: "关闭所有文件夹窗口",
  closeAll: "关闭所有窗口",
  minimizeFolders: "最小化所有文件夹窗口",
  minimizeAll: "最小化所有窗口",
} as const;
export type WindowAction = keyof typeof windowCommands;
export type WindowPlan = { options: WindowAction[]; correction: boolean };

const fillers = /^(?:(?:嗯+|呃+|啊+|哦+|诶|哎|那个|那就|现在|直接|麻烦|麻煩|帮我|幫我|帮忙|幫忙|请|請|你|您|给我|給我|先)[, ]*)+/u;
const reversal = /^(?:先?(?:别|別|不要|不用|不)(?:再)?[关關](?:[闭閉掉上])?(?:了)?|取消[关關][闭閉])[,。 ]*/u;
const change = /^(?:不对|不對|不是这个|不是這個|改为|改為|改成|换成|換成|改口|改一下)[,:。 ]*/u;
const minimize = /最小化/u;

// Chinese verb-first and 把 clauses. No generic "contains a window verb":
// a negation, result question, limited subset or second step must not be
// flattened into authority over every window.
export function windowPlan(raw: string): WindowPlan | undefined {
  if (raw.length > 128) return;
  let text = raw.normalize("NFKC").trim().replace(/[。.!\s]+$/u, "").replace(fillers, "");
  if (/[?吗嗎么呢“”「」"]|如何|为什么|怎样|是否|怎么|要不要|会不会|是不是|你觉得|你认为|如果|假如/u.test(text)) return;
  const cancelClose = reversal.test(text);
  if (cancelClose) text = text.replace(reversal, "").replace(fillers, "");
  const correction = cancelClose || change.test(text);
  if (correction) {
    for (let i = 0; i < 2 && change.test(text); i++) text = text.replace(change, "").replace(fillers, "");
    text = text.replace(/[,。 ]*(?:然后|再)?继续(?:执行|操作|吧)?$/u, "");
  }
  text = text.replace(/\s/g, "").replace(/(?:一下)?(?:吧|呀|啊)$/u, "").replace(/一下$/u, "");
  if (!text && cancelClose) return { options: [], correction: true };
  if (correction && /^最小化$/u.test(text)) return { correction, options: ["minimizeFolders", "minimizeAll"] };
  const tail = /^(?:把|将|將)?(.+?)(?:给我|给|給我|給)?(最小化|[关關][闭閉掉上]?)$/u.exec(text);
  const head = /^(最小化|[关關][闭閉掉上])(.+)$/u.exec(text);
  if (!tail && !head) return cancelClose && /最小化/u.test(text) ? { correction, options: [] } : undefined;
  const scope = tail ? tail[1] : head![2];
  const minimizeOnly = minimize.test(tail ? tail[2] : head![1]);
  if (cancelClose && !minimizeOnly) return;
  const target = /^(?:(?:所有|全部|桌面上?|当前|目前|现在|(?:已|已经|正在)?(?:打开|開啟|打開|开着))(?:的)?){0,4}(文件夹窗口|文件夹|資料夾視窗|資料夾|文件|窗口|視窗)(?:都|全部|全都|全|统统)?$/u.exec(scope);
  if (!target || !/所有|全部|都|统统|全$/u.test(scope)) {
    // A spoken correction without a named scope still suspends a close.
    if (correction && minimizeOnly && /^(?:都|全部|它们|它们都|这些|这些都|窗口|文件|文件夹|文件夹窗口)$/u.test(scope)) {
      return { correction, options: ["minimizeFolders", "minimizeAll"] };
    }
    if (cancelClose || correction && /窗口|视窗|視窗|文件夹|資料夾/.test(scope)) return { correction, options: [] };
    return;
  }
  const folders = /文件夹|資料夾/u.test(target[1]);
  const ambiguous = /^文件$/u.test(target[1]);
  const folder: WindowAction = minimizeOnly ? "minimizeFolders" : "closeFolders";
  const all: WindowAction = minimizeOnly ? "minimizeAll" : "closeAll";
  return { correction, options: ambiguous ? [folder, all] : [folders ? folder : all] };
}
