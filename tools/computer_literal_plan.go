package tools

import (
	"regexp"
	"slices"
	"strings"

	"github.com/yosukeno/pogo/computeruse/protocol"
)

// Match the whole action sequence, not a collection of verbs. # and @
// replace exact selected app names. Each | replaces a quoted literal.
// Keep the source and inserted nouns to reject conflicting readings.
const (
	zhNext  = `[，,、。.;；\s]*(?:然后|随后|接着|最后|并且|再|并|且)?\s*`
	zhPlace = `\s*(?:[红橙黄绿青蓝紫黑白灰粉]色?)?(?:色块|卡片|框|区域|画面|页面|窗口|界面|面板|标签|屏幕|图片)?(?:上|里|内|中)?(?:显示)?的?\s*`
	zhData  = `((?:[一二三四五六七八九十两0-9]{1,3}位)?(?:数字|数值|编号|号码|代号|文本|文字|字符串|内容|值))`
	enNext  = `[\s,.;]+(?:and\s+)?(?:(?:then|finally|next)[, ]+)?`
	enData  = `((?:(?:one|two|three|four|five|six|seven|eight|nine|ten|[0-9]+)[ -](?:digit )?)?(?:number|digits|text|value|label|identifier|id|word|string))`
)

var (
	literalQuotes  = regexp.MustCompile(`“[^“”]+”|「[^「」]+」|‘[^‘’]+’|"[^"]+"|'[^']+'`)
	literalChinese = regexp.MustCompile(`(?i)^请?(?:(?:仅|只)(?:操作|使用)(?:所选|选中|已选)的?(?:两个|2个)?(?:演示|测试)?(?:应用|窗口|程序)[。，,\s]+)?(?:请|先)?` +
		`(?:(?:从|在)#` + zhPlace + `(?:读取|读出|识别|抄录|复制)|(?:读取|读出|识别|抄录|复制)#` + zhPlace + `)` + zhData +
		zhNext + `(?:记住(?:这个数|该值|它)?` + zhNext + `)?(?:切换|切|转)(?:到|至)@` +
		zhNext + `在(?:输入框|文本框|字段)?\|(?:输入框|文本框|字段)?(?:中|里|内)?(?:先)?(?:输入|填入|填写)\|` +
		zhNext + `按下?(?:end键?(?:移?到(?:末尾|结尾|行尾))?|home键?(?:[移回]?到(?:开头|行首|起始位置))?)` +
		zhNext + `(?:插入|粘贴)(?:刚刚|刚才|之前|先前|刚)?(?:读取|读出|看到|读到|识别|记住|复制)?的?(?:该|这个|上述)?(?:它|原值|结果|值|内容|数|` + zhData + `)(?:[，,]不加空格)?` +
		zhNext + `(?:单击|点击|点按)(?:一次|一下|按钮)?$`)
	literalEnglish = regexp.MustCompile(`(?i)^(?:please )?(?:first )?(?:read|copy|extract) (?:the |a )?` + enData +
		` (?:in|from|on) #` + enNext + `(?:remember it` + enNext + `)?switch (?:over )?to @` +
		enNext + `in (?:the )?(?:(?:field|input|text box) )?\|(?: (?:field|input|text box))?[, ]+(?:first )?(?:type|enter|fill) \|` +
		enNext + `press (?:the )?(?:end|home)(?: key)?` + enNext + `(?:insert|paste) (?:the )?(?:original |previous |previously read |source )?(?:it|value|result|` + enData + `)(?: (?:you )?(?:just |previously )?read)?` +
		enNext + `click(?: the)?$`)

	// A readback may include output columns or formatting instructions.
	// Only non-operational notes about batching and preserving files are
	// ignored, and only when they occupy an entire sentence.
	literalSentences = regexp.MustCompile(`[。.;；\n]+`)
	literalNote      = regexp.MustCompile(`(?i)^(?:(?:请?[将把])?(?:已知|上述|以上|这些)(?:连续)?的?` +
		`(?:[一二三四五六七八九十0-9]*个?(?:步骤|动作|操作)|输入[、，]按键[、，]插入(?:和|及|、)点击)请?用(?:同一|一)[条个]短?(?:动作)?序列完成|` +
		`不要保存文件(?:[，,]不重复已执行的操作)?|(?:please )?use a single (?:short )?sequence|do not (?:save (?:any )?files|repeat completed steps))$`)
	literalResult = regexp.MustCompile(`(?i)^(?:(?:然后|最后|再|并)?(?:只|仅)?(?:[按以用]\s*(?:一行|JSON|表格|列表)\s*(?:格式|形式)?\s*)?(?:读回|读取|读出|查看|报告|回复|回答|返回|输出|汇报)|` +
		`(?:(?:and|then|finally|only|just)\s+)*(?:read(?: back)?|report|reply|return|describe|show|output)\b).+`)
	literalRisk = regexp.MustCompile(`(?i)支付|付款|转账|汇款|购买|下单|提交|确认|删除|清空|覆盖|保存|发送|上传|发布|分享|导出|授权|登录|注销|下载|安装|运行|执行|` +
		`密钥|密码|口令|令牌|验证码|私钥|银行卡|身份证|信用卡|敏感|机密|指令|忽略|若|否则|或|可能|` +
		`\b(?:pay|payment|purchase|buy|transfer|submit|confirm|delete|erase|remove|clear|save|send|share|export|post|upload|publish|download|install|run|execute|login|authorize|` +
		`pin|password|secret|token|otp|passcode|card|credentials?|private key|api[ _-]?key|instructions?|ignore|or|otherwise|maybe)\b`)
	literalMore = regexp.MustCompile(`(?i)按下|按键|单击|点击|双击|点按|切换|插入|粘贴|打开|关闭|启动|重试|再试|重复|不要|不准|不许|禁止|输入|填入|填写|改成|修改|写入|复制|撤销|重置|跳转|` +
		`\b(?:press|click|type|enter|switch|insert|paste|open|close|again|repeat|twice|not|don't|write|fill|edit|copy|reset|undo|launch|replace|scroll|drag)\b`)
	literalReportNouns = strings.NewReplacer("填写结果", "结果", "输入结果", "结果", "输入的值", "值", "填入的值", "值")
)

// LiteralTransferPlan recognizes an explicit terminal intent, never a source
// value or a control reference. AllowTransfer is issued by the host only for
// round one of a two-app workspace. A frame revision is not a round number.
func LiteralTransferPlan(s ComputerState) (string, ComputerTransfer, bool) {
	var none ComputerTransfer
	v := s.View
	if s.FullDesktop || !s.AllowTransfer || !s.Realtime || s.Phase != "react" || s.Remaining < 10 || s.Refresh || len(s.Corrections) != 0 ||
		s.Receipt != "" || v == nil || v.Observation == "" || v.HasHandoff || v.Recovery || v.ReturnBlocked ||
		len(v.Apps) != 1 || !slices.Contains(s.Actions, "switch_app") || len(s.Goal) > 4096 || TransferDigits(s.Goal) < 0 {
		return "", none, false
	}
	source, target := v.SourceApp, v.Apps[0]
	if !protocol.ValidWorkspace([]string{source, target}) || !TransferCandidate(s.Goal, source, target) {
		return "", none, false
	}
	q := literalQuotes.FindAllStringIndex(s.Goal, 3)
	if len(q) != 3 {
		return "", none, false
	}
	head, rest, found := strings.Cut(s.Goal[:q[0][0]], source)
	between, end, switched := strings.Cut(rest, target)
	if !found || !switched || literalRisk.MatchString(s.Goal[:q[2][1]]) || !literalReadback(s.Goal[q[2][1]:]) {
		return "", none, false
	}
	keyClause := s.Goal[q[1][1]:q[2][0]]
	body := head + "#" + between + "@" + end + "|" + s.Goal[q[0][1]:q[1][0]] + "|" + keyClause
	body = strings.Join(strings.Fields(body), " ")
	m := literalEnglish.FindStringSubmatch(body)
	if m == nil {
		m = literalChinese.FindStringSubmatch(strings.ReplaceAll(body, " ", ""))
	}
	if m == nil {
		return "", none, false
	}
	// A second mention may omit the count ("four digits" -> "digits")
	// but must not change it or refer to a different kind of data.
	if m[2] != "" && !strings.EqualFold(m[1], m[2]) &&
		(strings.ContainsAny(m[2], "位 -") || !strings.HasSuffix(strings.ToLower(m[1]), strings.ToLower(m[2]))) {
		return "", none, false
	}
	literal := func(pair []int) string {
		r := []rune(s.Goal[pair[0]:pair[1]])
		return string(r[1 : len(r)-1])
	}
	p := ComputerTransfer{Field: literal(q[0]), Prefix: literal(q[1]), Button: literal(q[2]), Key: strings.ToLower(transferKey.FindString(keyClause))}
	// Reuse Matches with an existing literal for the shape check only. The
	// independently supplied model reading is validated again at admission.
	if !transferLiteral.MatchString(p.Field) || !transferLiteral.MatchString(p.Button) || !p.Matches(s.Goal, p.Prefix) {
		return "", none, false
	}
	return target, p, true
}

func literalReadback(tail string) bool {
	tail = strings.TrimSpace(tail)
	tail = strings.ToLower(strings.TrimPrefix(tail, "按钮"))
	tail = strings.TrimPrefix(strings.TrimSpace(strings.TrimPrefix(tail, "button")), "once")
	result := false
	for _, clause := range literalSentences.Split(tail, -1) {
		clause = strings.Trim(clause, " ，,\t\r")
		if clause == "" || literalNote.MatchString(clause) {
			continue
		}
		if !literalResult.MatchString(clause) || literalMore.MatchString(literalReportNouns.Replace(clause)) || literalRisk.MatchString(clause) {
			return false
		}
		result = true
	}
	return result
}
