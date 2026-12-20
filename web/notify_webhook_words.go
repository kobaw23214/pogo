package web

// What a webhook notification says (notify_webhook.go), in the language the
// account's page was in when the address was saved. Only "which Agent, which
// conversation, what happened, a link": the Agent's name, the conversation's
// title only when the account asked for it (it comes from the first message),
// otherwise when the conversation began.

import (
	"fmt"
	"net/url"
	"strings"
	"time"

	"github.com/yosukeno/pogo/webunit"
)

type webhookWords struct {
	what        map[string]string // approval, question, done, failed: the head line's "怎么了"
	noun        map[string]string // the same, as a merged message counts them
	unit        map[string]string // what became of a service, by its notice
	service     string            // "Web 服务"
	looking     string            // "Agent 正在排查": the Agent on a service was asked to look into it
	capped      string            // "今天的 %d 次已经用完，没有叫 Agent": it was not, the day's were used up
	services    func(n int) string
	titled      string // "对话：%s"
	began       string // "%s 开始的对话"
	somewhere   string // a conversation whose start is not known
	took        string // "（用了 %s）"
	open        string // "打开：%s"
	merged      func(n int) string
	count       func(noun string, n int) string
	sep, end    string
	test        string
	seconds     func(n int) string
	minutes     func(n int) string
	hours       func(n int) string
	hoursAndMin func(h, m int) string
}

func webhookPlural(n int, one, many string) string {
	if n == 1 {
		return fmt.Sprintf(one, n)
	}
	return fmt.Sprintf(many, n)
}

var webhookLanguages = map[string]webhookWords{
	"zh-CN": {
		what:      map[string]string{"approval": "等你确认", "question": "有问题等你回答", "done": "已完成", "failed": "出错停下了"},
		unit:      map[string]string{webunit.NoticeGaveUp: "停了，没有再拉起", webunit.NoticeExpired: "运行时间到了，已停止", webunit.NoticeRolledBack: "新的一版没启动起来，已退回", webunit.NoticeRestoreInterrupted: "恢复数据被打断，服务停着", webunit.NoticeProposed: "有新的一版等你确认", webunit.NoticeAsked: "有一件事等你确认", webunit.NoticeNotUsed: "新的一版没换上"},
		service:   "Web 服务",
		looking:   "Agent 正在排查",
		capped:    "今天的 %d 次已经用完，没有叫 Agent",
		services:  func(n int) string { return fmt.Sprintf("%d 个 Web 服务有新情况", n) },
		noun:      map[string]string{"approval": "等你确认", "question": "等你回答", "done": "已完成", "failed": "出错停下"},
		titled:    "对话：%s",
		began:     "%s 开始的对话",
		somewhere: "一场对话",
		took:      "（用了 %s）",
		open:      "打开：%s",
		merged:    func(n int) string { return fmt.Sprintf("%d 个会话有新进展", n) },
		count:     func(noun string, n int) string { return fmt.Sprintf("%d 个%s", n, noun) },
		sep:       "，", end: "。",
		test:        "这是 Pogo 的测试通知，收到就说明设置好了。",
		seconds:     func(n int) string { return fmt.Sprintf("%d 秒", n) },
		minutes:     func(n int) string { return fmt.Sprintf("%d 分钟", n) },
		hours:       func(n int) string { return fmt.Sprintf("%d 小时", n) },
		hoursAndMin: func(h, m int) string { return fmt.Sprintf("%d 小时 %d 分钟", h, m) },
	},
	"zh-TW": {
		what:      map[string]string{"approval": "等你確認", "question": "有問題等你回答", "done": "已完成", "failed": "出錯停下了"},
		unit:      map[string]string{webunit.NoticeGaveUp: "停了，沒有再拉起", webunit.NoticeExpired: "執行時間到了，已停止", webunit.NoticeRolledBack: "新的一版沒啟動起來，已退回", webunit.NoticeRestoreInterrupted: "還原資料被打斷，服務停著", webunit.NoticeProposed: "有新的一版等你確認", webunit.NoticeAsked: "有一件事等你確認", webunit.NoticeNotUsed: "新的一版沒換上"},
		service:   "Web 服務",
		looking:   "Agent 正在排查",
		capped:    "今天的 %d 次已經用完，沒有叫 Agent",
		services:  func(n int) string { return fmt.Sprintf("%d 個 Web 服務有新情況", n) },
		noun:      map[string]string{"approval": "等你確認", "question": "等你回答", "done": "已完成", "failed": "出錯停下"},
		titled:    "對話：%s",
		began:     "%s 開始的對話",
		somewhere: "一場對話",
		took:      "（用了 %s）",
		open:      "打開：%s",
		merged:    func(n int) string { return fmt.Sprintf("%d 個對話有新進展", n) },
		count:     func(noun string, n int) string { return fmt.Sprintf("%d 個%s", n, noun) },
		sep:       "，", end: "。",
		test:        "這是 Pogo 的測試通知，收到就表示設定好了。",
		seconds:     func(n int) string { return fmt.Sprintf("%d 秒", n) },
		minutes:     func(n int) string { return fmt.Sprintf("%d 分鐘", n) },
		hours:       func(n int) string { return fmt.Sprintf("%d 小時", n) },
		hoursAndMin: func(h, m int) string { return fmt.Sprintf("%d 小時 %d 分鐘", h, m) },
	},
	"en": {
		what:      map[string]string{"approval": "waiting for your confirmation", "question": "has a question for you", "done": "finished", "failed": "stopped on an error"},
		unit:      map[string]string{webunit.NoticeGaveUp: "stopped and is not being restarted", webunit.NoticeExpired: "stopped: its running time is over", webunit.NoticeRolledBack: "went back to the previous version: the new one did not start", webunit.NoticeRestoreInterrupted: "is stopped: putting its data back was interrupted", webunit.NoticeProposed: "has a new version waiting for you to confirm", webunit.NoticeAsked: "has a request waiting for you to confirm", webunit.NoticeNotUsed: "a new version could not be put into use"},
		service:   "Web service",
		looking:   "its Agent is looking into it",
		capped:    "its Agent was not asked: today's %d are used up",
		services:  func(n int) string { return webhookPlural(n, "News of %d Web service", "News of %d Web services") },
		noun:      map[string]string{"approval": "waiting for confirmation", "question": "with a question", "done": "finished", "failed": "stopped on an error"},
		titled:    "Conversation: %s",
		began:     "The conversation begun at %s",
		somewhere: "A conversation",
		took:      " (took %s)",
		open:      "Open: %s",
		merged:    func(n int) string { return webhookPlural(n, "News in %d conversation", "News in %d conversations") },
		count:     func(noun string, n int) string { return fmt.Sprintf("%d %s", n, noun) },
		sep:       ", ", end: ".",
		test:    "This is Pogo's test notification. If it arrived, it is set up.",
		seconds: func(n int) string { return webhookPlural(n, "%d second", "%d seconds") },
		minutes: func(n int) string { return webhookPlural(n, "%d minute", "%d minutes") },
		hours:   func(n int) string { return webhookPlural(n, "%d hour", "%d hours") },
		hoursAndMin: func(h, m int) string {
			return webhookPlural(h, "%d hour", "%d hours") + " " + webhookPlural(m, "%d minute", "%d minutes")
		},
	},
	"ja": {
		what:      map[string]string{"approval": "確認待ちです", "question": "質問があります", "done": "完了しました", "failed": "エラーで止まりました"},
		unit:      map[string]string{webunit.NoticeGaveUp: "停止し、自動では再起動しません", webunit.NoticeExpired: "稼働時間が終わり、停止しました", webunit.NoticeRolledBack: "新しいバージョンが起動せず、元に戻しました", webunit.NoticeRestoreInterrupted: "データの復元が中断され、停止しています", webunit.NoticeProposed: "新しいバージョンがあなたの確認を待っています", webunit.NoticeAsked: "あなたの確認を待っている依頼があります", webunit.NoticeNotUsed: "新しいバージョンに切り替えられませんでした"},
		service:   "Web サービス",
		looking:   "Agent が調べています",
		capped:    "今日の %d 回を使い切ったため、Agent には頼んでいません",
		services:  func(n int) string { return fmt.Sprintf("%d 件の Web サービスに動きがありました", n) },
		noun:      map[string]string{"approval": "確認待ち", "question": "質問", "done": "完了", "failed": "エラーで停止"},
		titled:    "会話：%s",
		began:     "%s に始まった会話",
		somewhere: "ある会話",
		took:      "（所要 %s）",
		open:      "開く：%s",
		merged:    func(n int) string { return fmt.Sprintf("%d 件の会話に動きがありました", n) },
		count:     func(noun string, n int) string { return fmt.Sprintf("%s %d 件", noun, n) },
		sep:       "、", end: "。",
		test:        "Pogo のテスト通知です。届いていれば設定は完了です。",
		seconds:     func(n int) string { return fmt.Sprintf("%d 秒", n) },
		minutes:     func(n int) string { return fmt.Sprintf("%d 分", n) },
		hours:       func(n int) string { return fmt.Sprintf("%d 時間", n) },
		hoursAndMin: func(h, m int) string { return fmt.Sprintf("%d 時間 %d 分", h, m) },
	},
	"ko": {
		what:      map[string]string{"approval": "확인을 기다리고 있습니다", "question": "질문이 있습니다", "done": "완료했습니다", "failed": "오류로 멈췄습니다"},
		unit:      map[string]string{webunit.NoticeGaveUp: "멈췄고 자동으로 다시 시작되지 않습니다", webunit.NoticeExpired: "실행 시간이 끝나 멈췄습니다", webunit.NoticeRolledBack: "새 버전이 시작되지 않아 되돌렸습니다", webunit.NoticeRestoreInterrupted: "데이터 복원이 중단되어 멈춰 있습니다", webunit.NoticeProposed: "새 버전이 확인을 기다리고 있습니다", webunit.NoticeAsked: "확인을 기다리는 요청이 있습니다", webunit.NoticeNotUsed: "새 버전으로 바꾸지 못했습니다"},
		service:   "Web 서비스",
		looking:   "Agent가 살펴보고 있습니다",
		capped:    "오늘 %d번을 다 써서 Agent를 부르지 않았습니다",
		services:  func(n int) string { return fmt.Sprintf("Web 서비스 %d개에 새 소식이 있습니다", n) },
		noun:      map[string]string{"approval": "확인 대기", "question": "질문", "done": "완료", "failed": "오류로 멈춤"},
		titled:    "대화: %s",
		began:     "%s에 시작한 대화",
		somewhere: "대화",
		took:      " (%s 걸림)",
		open:      "열기: %s",
		merged:    func(n int) string { return fmt.Sprintf("대화 %d개에 새 소식이 있습니다", n) },
		count:     func(noun string, n int) string { return fmt.Sprintf("%s %d개", noun, n) },
		sep:       ", ", end: ".",
		test:        "Pogo 테스트 알림입니다. 받으셨다면 설정이 끝났습니다.",
		seconds:     func(n int) string { return fmt.Sprintf("%d초", n) },
		minutes:     func(n int) string { return fmt.Sprintf("%d분", n) },
		hours:       func(n int) string { return fmt.Sprintf("%d시간", n) },
		hoursAndMin: func(h, m int) string { return fmt.Sprintf("%d시간 %d분", h, m) },
	},
	"de": {
		what:      map[string]string{"approval": "wartet auf Ihre Bestätigung", "question": "hat eine Frage an Sie", "done": "ist fertig", "failed": "wurde durch einen Fehler angehalten"},
		unit:      map[string]string{webunit.NoticeGaveUp: "läuft nicht mehr und wird nicht neu gestartet", webunit.NoticeExpired: "läuft nicht mehr: die Laufzeit ist abgelaufen", webunit.NoticeRolledBack: "läuft wieder mit der vorherigen Version: die neue startete nicht", webunit.NoticeRestoreInterrupted: "läuft nicht: das Wiederherstellen der Daten wurde unterbrochen", webunit.NoticeProposed: "hat eine neue Version, die auf Ihre Bestätigung wartet", webunit.NoticeAsked: "hat eine Anfrage, die auf Ihre Bestätigung wartet", webunit.NoticeNotUsed: "eine neue Version ließ sich nicht in Betrieb nehmen"},
		service:   "Web-Dienst",
		looking:   "der Agent sieht nach",
		capped:    "der Agent wurde nicht gerufen: die %d Male für heute sind aufgebraucht",
		services:  func(n int) string { return webhookPlural(n, "Neues bei %d Web-Dienst", "Neues bei %d Web-Diensten") },
		noun:      map[string]string{"approval": "wartet auf Bestätigung", "question": "mit Frage", "done": "fertig", "failed": "durch Fehler angehalten"},
		titled:    "Unterhaltung: %s",
		began:     "Die um %s begonnene Unterhaltung",
		somewhere: "Eine Unterhaltung",
		took:      " (Dauer: %s)",
		open:      "Öffnen: %s",
		merged:    func(n int) string { return webhookPlural(n, "Neues in %d Unterhaltung", "Neues in %d Unterhaltungen") },
		count:     func(noun string, n int) string { return fmt.Sprintf("%s: %d", noun, n) },
		sep:       ", ", end: ".",
		test:    "Dies ist die Testbenachrichtigung von Pogo. Wenn sie ankommt, ist alles eingerichtet.",
		seconds: func(n int) string { return webhookPlural(n, "%d Sekunde", "%d Sekunden") },
		minutes: func(n int) string { return webhookPlural(n, "%d Minute", "%d Minuten") },
		hours:   func(n int) string { return webhookPlural(n, "%d Stunde", "%d Stunden") },
		hoursAndMin: func(h, m int) string {
			return webhookPlural(h, "%d Stunde", "%d Stunden") + " " + webhookPlural(m, "%d Minute", "%d Minuten")
		},
	},
	"fr": {
		what:    map[string]string{"approval": "attend votre confirmation", "question": "a une question pour vous", "done": "a terminé", "failed": "s’est arrêté sur une erreur"},
		unit:    map[string]string{webunit.NoticeGaveUp: "s’est arrêté et n’est plus relancé", webunit.NoticeExpired: "s’est arrêté : sa durée de marche est écoulée", webunit.NoticeRolledBack: "est revenu à la version précédente : la nouvelle n’a pas démarré", webunit.NoticeRestoreInterrupted: "est arrêté : la restauration de ses données a été interrompue", webunit.NoticeProposed: "a une nouvelle version qui attend votre confirmation", webunit.NoticeAsked: "a une demande qui attend votre confirmation", webunit.NoticeNotUsed: "une nouvelle version n’a pas pu être mise en service"},
		service: "Service web",
		looking: "l’Agent examine le problème",
		capped:  "l’Agent n’a pas été appelé : les %d fois du jour sont épuisées",
		services: func(n int) string {
			return webhookPlural(n, "Du nouveau pour %d service web", "Du nouveau pour %d services web")
		},
		noun:      map[string]string{"approval": "confirmation attendue", "question": "question", "done": "terminé", "failed": "arrêté sur une erreur"},
		titled:    "Conversation : %s",
		began:     "La conversation commencée à %s",
		somewhere: "Une conversation",
		took:      " (durée : %s)",
		open:      "Ouvrir : %s",
		merged: func(n int) string {
			return webhookPlural(n, "Du nouveau dans %d conversation", "Du nouveau dans %d conversations")
		},
		count: func(noun string, n int) string { return fmt.Sprintf("%s : %d", noun, n) },
		sep:   ", ", end: ".",
		test:        "Ceci est la notification de test de Pogo. Si vous la recevez, tout est prêt.",
		seconds:     func(n int) string { return fmt.Sprintf("%d s", n) },
		minutes:     func(n int) string { return fmt.Sprintf("%d min", n) },
		hours:       func(n int) string { return fmt.Sprintf("%d h", n) },
		hoursAndMin: func(h, m int) string { return fmt.Sprintf("%d h %d min", h, m) },
	},
	"es": {
		what:    map[string]string{"approval": "espera tu confirmación", "question": "tiene una pregunta para ti", "done": "terminó", "failed": "se detuvo por un error"},
		unit:    map[string]string{webunit.NoticeGaveUp: "se detuvo y no se vuelve a iniciar", webunit.NoticeExpired: "se detuvo: terminó su tiempo de ejecución", webunit.NoticeRolledBack: "volvió a la versión anterior: la nueva no arrancó", webunit.NoticeRestoreInterrupted: "está detenido: se interrumpió la restauración de sus datos", webunit.NoticeProposed: "tiene una versión nueva que espera su confirmación", webunit.NoticeAsked: "tiene una solicitud que espera su confirmación", webunit.NoticeNotUsed: "no se pudo poner en uso una versión nueva"},
		service: "Servicio web",
		looking: "el Agent lo está revisando",
		capped:  "no se llamó al Agent: ya se usaron las %d veces de hoy",
		services: func(n int) string {
			return webhookPlural(n, "Novedades en %d servicio web", "Novedades en %d servicios web")
		},
		noun:      map[string]string{"approval": "esperan confirmación", "question": "con pregunta", "done": "terminadas", "failed": "detenidas por un error"},
		titled:    "Conversación: %s",
		began:     "La conversación iniciada a las %s",
		somewhere: "Una conversación",
		took:      " (duró %s)",
		open:      "Abrir: %s",
		merged: func(n int) string {
			return webhookPlural(n, "Novedades en %d conversación", "Novedades en %d conversaciones")
		},
		count: func(noun string, n int) string { return fmt.Sprintf("%s: %d", noun, n) },
		sep:   ", ", end: ".",
		test:        "Esta es la notificación de prueba de Pogo. Si la recibes, ya está configurado.",
		seconds:     func(n int) string { return fmt.Sprintf("%d s", n) },
		minutes:     func(n int) string { return fmt.Sprintf("%d min", n) },
		hours:       func(n int) string { return fmt.Sprintf("%d h", n) },
		hoursAndMin: func(h, m int) string { return fmt.Sprintf("%d h %d min", h, m) },
	},
}

// webhookWordsFor is the account's language, or Chinese.
func webhookWordsFor(locale string) webhookWords {
	return webhookLanguages[webhookLanguage(locale)]
}

// webhookLanguage is which of the languages words are written in for a locale.
func webhookLanguage(locale string) string {
	if _, ok := webhookLanguages[locale]; ok {
		return locale
	}
	if strings.HasPrefix(locale, "zh") {
		if strings.Contains(locale, "TW") || strings.Contains(locale, "HK") || strings.Contains(locale, "Hant") {
			return "zh-TW"
		}
		return "zh-CN"
	}
	if code := strings.SplitN(locale, "-", 2)[0]; webhookLanguages[code].service != "" {
		return code
	}
	return "zh-CN"
}

func (w webhookWords) duration(d time.Duration) string {
	seconds := int(d.Round(time.Second) / time.Second)
	if seconds < 60 {
		return w.seconds(max(seconds, 1))
	}
	minutes := int((d + 30*time.Second) / time.Minute)
	if minutes < 60 {
		return w.minutes(minutes)
	}
	h, m := minutes/60, minutes%60
	if m == 0 {
		return w.hours(h)
	}
	return w.hoursAndMin(h, m)
}

// webhookZone is the account's time zone as its page reported it.
func webhookZone(cfg webhookConfig) *time.Location {
	if cfg.TimeZone != "" {
		if loc, err := time.LoadLocation(cfg.TimeZone); err == nil {
			return loc
		}
	}
	return time.FixedZone("", cfg.UTCOffset*60)
}

// webhookLink is the conversation's address on the account's page: the
// origin it saved the setting from, and the conversation's own path. A service
// is found on its Agent's page.
func webhookLink(origin string, ev webhookEvent) string {
	switch {
	case origin == "":
		return ""
	case ev.Service != "" && ev.AgentID != "" && ev.Session != "":
		// Its Agent was asked to look into it, in that conversation.
		return origin + "/manage/agents/" + url.PathEscape(ev.AgentID) + "/chat?c=" + url.QueryEscape(ev.Session)
	case ev.Service != "" && ev.AgentID != "":
		return origin + "/manage/agents/" + url.PathEscape(ev.AgentID) + "/chat"
	case ev.Service != "":
		return origin + "/manage"
	case ev.Session == "":
		return ""
	case ev.AgentID != "":
		return origin + "/manage/agents/" + url.PathEscape(ev.AgentID) + "/chat?c=" + url.QueryEscape(ev.Session)
	}
	return origin + "/?c=" + url.QueryEscape(ev.Session)
}

// webhookOrder is the order a merged message counts things in.
var webhookOrder = []string{"done", "failed", "approval", "question"}

func composeWebhook(cfg webhookConfig, events []webhookEvent, facts map[string]webhookFacts, now time.Time) webhookMessage {
	w := webhookWordsFor(cfg.Locale)
	zone := webhookZone(cfg)
	items := make([]map[string]any, 0, len(events))
	for _, ev := range events {
		item := map[string]any{"kind": ev.Kind, "what": ev.What, "agent": ev.Agent}
		if link := webhookLink(cfg.Origin, ev); link != "" {
			item["url"] = link
		}
		if cfg.WithTitle && facts[ev.Session].title != "" {
			item["conversation"] = cutRunes(strings.TrimSpace(facts[ev.Session].title), 30)
		}
		if ev.Took > 0 {
			item["took_seconds"] = int(ev.Took / time.Second)
		}
		if ev.Service != "" {
			item["service"], item["version"] = ev.Service, ev.Version
			if ev.Version > 0 {
				item["version_label"] = webUnitWakeLabel(ev.VersionLabel, ev.Version)
			}
			if ev.Restored > 0 {
				item["restored_version"], item["restored_version_label"] = ev.Restored, webUnitWakeLabel(ev.RestoredLabel, ev.Restored)
			}
		}
		items = append(items, item)
	}
	var lines []string
	if len(events) == 1 {
		ev := events[0]
		if ev.Service != "" {
			lines = append(lines, "Pogo · "+webhookServiceLine(w, ev), webhookVersionLine(w, ev))
		} else {
			what := w.what[ev.What]
			head := "Pogo · " + what
			if name := strings.TrimSpace(ev.Agent); name != "" {
				head = "Pogo · " + cutRunes(name, 40) + " · " + what
			}
			lines = append(lines, head, webhookConversationLine(w, cfg, ev, facts[ev.Session], zone, now))
		}
		if link := webhookLink(cfg.Origin, ev); link != "" {
			lines = append(lines, fmt.Sprintf(w.open, link))
		}
	} else {
		sessions := map[string]bool{}
		counts := map[string]int{}
		var services []string
		for _, ev := range events {
			if ev.Service != "" {
				services = append(services, webhookServiceLine(w, ev))
				continue
			}
			sessions[ev.Session] = true
			counts[ev.What]++
		}
		var parts []string
		for _, what := range webhookOrder {
			if counts[what] > 0 {
				parts = append(parts, w.count(w.noun[what], counts[what]))
			}
		}
		if len(parts) > 0 {
			lines = append(lines, "Pogo · "+w.merged(len(sessions)), strings.Join(parts, w.sep)+w.end)
		} else {
			lines = append(lines, "Pogo · "+w.services(len(services)))
		}
		if len(services) > webhookServices {
			services = append(services[:webhookServices], "…")
		}
		lines = append(lines, services...)
		if cfg.Origin != "" {
			lines = append(lines, fmt.Sprintf(w.open, cfg.Origin+"/manage"))
		}
	}
	return webhookMessage{text: strings.Join(lines, "\n"), items: items}
}

// webhookServices is how many services a merged message names.
const webhookServices = 5

func webhookServiceLine(w webhookWords, ev webhookEvent) string {
	return cutRunes(strings.TrimSpace(ev.Service), 40) + " · " + w.unit[ev.What]
}

// webhookVersionLine says which version of a service it is about: "Web 服务 ·
// v5.0.0 → v4.0.0" of one that was gone back from. A version is what it is
// called, in every language.
func webhookVersionLine(w webhookWords, ev webhookEvent) string {
	line := w.service
	if ev.Version > 0 {
		line += " · " + webUnitWakeLabel(ev.VersionLabel, ev.Version)
	}
	if ev.Restored > 0 {
		line += " → " + webUnitWakeLabel(ev.RestoredLabel, ev.Restored)
	}
	switch {
	case ev.Session != "":
		line += " · " + w.looking
	case ev.Capped > 0:
		line += " · " + fmt.Sprintf(w.capped, ev.Capped)
	}
	return line
}

func webhookConversationLine(w webhookWords, cfg webhookConfig, ev webhookEvent, f webhookFacts, zone *time.Location, now time.Time) string {
	var line string
	switch {
	case cfg.WithTitle && strings.TrimSpace(f.title) != "":
		line = fmt.Sprintf(w.titled, cutRunes(strings.TrimSpace(f.title), 30))
	case !f.began.IsZero():
		began := f.began.In(zone)
		stamp := began.Format("15:04")
		if y, m, d := began.Date(); y != now.In(zone).Year() || m != now.In(zone).Month() || d != now.In(zone).Day() {
			stamp = began.Format("01-02 15:04")
		}
		line = fmt.Sprintf(w.began, stamp)
	default:
		line = w.somewhere
	}
	if ev.Kind == "finished" && ev.Took > 0 {
		line += fmt.Sprintf(w.took, w.duration(ev.Took))
	}
	return line
}
