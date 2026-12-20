package tools

import (
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/yosukeno/pogo/webservice"
)

// What an Agent asks the owner of one of its standing services to have done
// (webunit.Ask): make a service, start, stop or restart it, put a version into
// use, rename it, change its settings, fill in a secret. The host asks on a
// card of its own and acts only on a yes; nothing is done where nobody would
// answer. start, stop, restart and rename are the actions of the
// conversation's websites, which take a standing service's ID as a request;
// the other four are the standing services' own.

var (
	webServiceAskActions   = []string{"create", "activate", "configure", "secret", "restore", "delete", "unset_secret"}
	webServiceUnitRequests = []string{"start", "stop", "restart", "rename"}
)

// webServiceAsks reports a call that is such a request.
func webServiceAsks(req webservice.Request) bool {
	return slices.Contains(webServiceAskActions, req.Action) ||
		slices.Contains(webServiceUnitRequests, req.Action) && strings.HasPrefix(req.ServiceID, webServiceUnitPrefix)
}

// WebServiceAsksOwner reports a call that the host asks the owner about on a
// card of its own before anything is done, in every mode and once: the gate
// need not ask as well (web/policy.go), as for a proposal.
func WebServiceAsksOwner(raw json.RawMessage) bool {
	req, err := decodeWebService(raw, true)
	return err == nil && webServiceAsks(req)
}

// webServiceSecretName is how a secret is named in pogo-web.json.
var webServiceSecretName = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]{0,127}$`)

// webServiceAskRunes is how long a request's message may be.
const webServiceAskRunes = 500

// webServiceAskTakes is what a request of its kind takes besides action.
func webServiceAskTakes(action string) []string {
	accepts := []string{"operation_id", "service_id", "message"}
	switch action {
	case "create":
		accepts = append(accepts, "display_name", "profile", "version")
	case "start", "restart", "activate":
		accepts = append(accepts, "wait_seconds")
		if action == "activate" {
			accepts = append(accepts, "service_version")
		}
	case "rename":
		accepts = append(accepts, "display_name")
	case "configure":
		accepts = append(accepts, "settings", "wait_seconds")
	case "secret":
		accepts = append(accepts, "secret", "wait_seconds")
	case "restore":
		accepts = append(accepts, "backup_id")
	case "unset_secret":
		accepts = append(accepts, "secret")
	}
	return accepts
}

// webServiceAskFieldError refuses a field a request of its kind does not take,
// with where it goes instead and what the request takes.
func webServiceAskFieldError(action, field string) error {
	message := fmt.Sprintf("%s does not accept %s", action, field)
	switch {
	case action == "configure" && (field == "env" || field == "resources" || field == "swap_when_tested"):
		message += `; put it inside settings, e.g. {"settings":{"env":{"LOG_LEVEL":"debug"},"resources":{"memory_mib":1024}}}`
	case field == "secrets" || field == "value":
		message += "; secret takes the secret's name only, and the owner types its value on the card"
	}
	return errors.New(message + webServiceTakesText(action, field, webServiceAskTakes(action)))
}

// checkAskCall checks the shape of a request. Which service, name, version,
// setting or secret is acceptable is the host's to say.
func checkAskCall(req webservice.Request, fields map[string]json.RawMessage) error {
	accepts := webServiceAskTakes(req.Action)
	for field := range fields {
		if field != "action" && !slices.Contains(accepts, field) {
			return webServiceAskFieldError(req.Action, field)
		}
	}
	if !webServiceID.MatchString(req.OperationID) {
		return errors.New("operation_id must be 1-128 letters, digits, hyphens or underscores")
	}
	if message := strings.TrimSpace(req.Message); strings.ContainsAny(message, "\r\n") || utf8.RuneCountInString(message) > webServiceAskRunes {
		return fmt.Errorf("message is one line for the owner, of at most %d characters", webServiceAskRunes)
	}
	if most := int(webservice.MaxBuildWait.Seconds()); req.WaitSeconds < 0 || req.WaitSeconds > most {
		return fmt.Errorf("wait_seconds must be between 1 and %d", most)
	}
	if req.Action == "create" {
		switch {
		case req.ServiceID != "" && (!strings.HasPrefix(req.ServiceID, webServiceRecordPrefix) || !webServiceID.MatchString(req.ServiceID)):
			return errors.New("create takes no service_id for a new service, or the service_id of this conversation's website (ws_…) to keep it")
		case req.ServiceID == "" && strings.TrimSpace(req.DisplayName) == "":
			return errors.New("create needs display_name, and profile unless the default one will do")
		case req.Profile != "" && !webServiceProfile.MatchString(req.Profile), req.Version != "" && !webServiceVersion.MatchString(req.Version):
			return errors.New("profile and version must be one of the platform's, as list or the tool's profiles say")
		}
		return nil
	}
	if !strings.HasPrefix(req.ServiceID, webServiceUnitPrefix) || !webServiceID.MatchString(req.ServiceID) {
		return fmt.Errorf("%s takes a standing service's service_id, as list gives it under standing_services", req.Action)
	}
	switch req.Action {
	case "activate":
		if req.ServiceVersion.IsZero() {
			return errors.New("activate needs service_version: the stored version to put into use, such as v26.11.30-rc.1")
		}
		if err := checkServiceVersion(req.ServiceVersion); err != nil {
			return err
		}
	case "rename":
		if strings.TrimSpace(req.DisplayName) == "" {
			return errors.New("rename needs display_name")
		}
	case "configure":
		if s := req.Settings; s == nil || len(s.Env) == 0 && len(s.Resources) == 0 && s.SwapWhenTested == nil {
			return errors.New(`configure needs settings with env, resources or swap_when_tested, e.g. {"settings":{"env":{"LOG_LEVEL":"debug"}}}`)
		}
	case "secret":
		if !webServiceSecretName.MatchString(req.Secret) {
			return errors.New("secret needs the name of a secret pogo-web.json declares, such as DB_PASSWORD")
		}
	case "unset_secret":
		if !webServiceSecretName.MatchString(req.Secret) {
			return errors.New("unset_secret needs secret: the name of one of the service's secrets")
		}
	case "restore":
		if !webServiceID.MatchString(req.BackupID) {
			return errors.New("restore needs backup_id: one of the backups that backups lists")
		}
	}
	return nil
}

// What the model reads of the requests: the action's arguments and two
// parameters. Each byte of it is read on every call of a conversation that has
// standing services, so the description does not say it again.
const webServiceAskActionText = ". Owner-confirmed: create (display_name, profile, version, or a website's service_id to keep); start/stop/restart/rename/activate/configure/secret, restore (backup_id), delete, unset_secret (a standing service_id)"

// webServiceAskParameters are the parameters only the requests take.
func webServiceAskParameters(p map[string]any) {
	p["settings"] = prop("object", "configure: env {NAME: value}, resources {cpus|memory_mib|pids|start_timeout_seconds: number}, swap_when_tested; null unsets")
	p["secret"] = prop("string", "secret, unset_secret: its name in pogo-web.json")
	p["backup_id"] = prop("string", "restore: from backups")
}

// askRefusal is what follows a refusal of a request: what to do about it.
func askRefusal(refused *webservice.Error) string {
	switch refused.Code {
	case "CONFIRMATION_UNAVAILABLE":
		return "\nNothing was done. Say what you asked for and that the owner can do it in the service's panel."
	case "SECRET_NOT_DECLARED":
		return "\nRecovery: checkout, declare the secret in pogo-web.json's env, build, propose; once that version is stored, ask for the secret again."
	case "BACKUP_NOT_FOUND":
		return "\nRecovery: read backups and use one of its backup_id values."
	case "PERMISSION_DENIED":
		if refused.Details["role"] == "editor" {
			return "\nTell the user that its owner decides this."
		}
	case "QUOTA_EXCEEDED":
		if refused.Details["scope"] == "services" {
			return "\nTell the user the account has as many services as it may: one has to be deleted in the panel, or an administrator raises the limit."
		}
	}
	return ""
}
