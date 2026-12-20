package taskqueue

import (
	"bytes"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"unicode/utf8"

	af "github.com/yosukeno/pogo/agentworkflow"
)

const (
	MCPEventMaxReaders        = 64
	MCPEventMaxAccountReaders = 16
	MCPEventMaxSourceReaders  = 8
)

var ErrMCPEventCapacity = fmt.Errorf("%w: event subscription capacity reached", ErrConflict)

type MCPEventSettings struct {
	Enabled bool  `json:"enabled"`
	Epoch   int64 `json:"epoch"`
}

type MCPEventGrant struct {
	ID                string          `json:"id"`
	OwnerID           string          `json:"owner_id"`
	AccountID         string          `json:"account_id"`
	Owner             json.RawMessage `json:"owner,omitempty"`
	SourceName        string          `json:"source_name"`
	SourceFingerprint string          `json:"source_fingerprint"`
	Label             string          `json:"label,omitempty"`
	IdentityMode      string          `json:"identity_mode"`
	Revoked           bool            `json:"revoked"`
	SourceDisabled    bool            `json:"source_disabled"`
	RevokeReason      string          `json:"revoke_reason,omitempty"`
}

type MCPEventSubscription struct {
	ID                 string            `json:"id"`
	OwnerID            string            `json:"owner_id"`
	AccountID          string            `json:"account_id"`
	GrantID            string            `json:"grant_id"`
	EventName          string            `json:"event_name"`
	Arguments          json.RawMessage   `json:"arguments"`
	AgentID            string            `json:"agent_id"`
	WorkflowID         string            `json:"workflow_id"`
	VersionID          string            `json:"version_id"`
	Mapping            map[string]string `json:"mapping"`
	Enabled            bool              `json:"enabled"`
	LastReason         string            `json:"last_reason,omitempty"`
	LastDetail         string            `json:"last_detail,omitempty"`
	State              string            `json:"state"`
	Revision           int64             `json:"revision"`
	Generation         int64             `json:"generation"`
	CheckpointRevision int64             `json:"checkpoint_revision"`
	Cursor             *string           `json:"-"`
	BlockedEventID     *string           `json:"blocked_event_id,omitempty"`
	UpdatedAt          int64             `json:"updated_at"`
	LastCheckpointAt   int64             `json:"last_checkpoint_at"`
}

type MCPEventReceipt struct {
	SubscriptionID string `json:"subscription_id"`
	EventID        string `json:"event_id"`
	RunID          string `json:"run_id,omitempty"`
	ExecutionID    string `json:"execution_id,omitempty"`
	Outcome        string `json:"outcome"`
	Actor          string `json:"actor,omitempty"`
	Reason         string `json:"reason,omitempty"`
	VersionID      string `json:"version_id"`
	Revision       int64  `json:"revision"`
	At             int64  `json:"at"`
	Duplicates     int64  `json:"duplicates"`
}

type MCPEventLog struct {
	ID          int64  `json:"id"`
	At          int64  `json:"at"`
	Kind        string `json:"kind"`
	Actor       string `json:"actor,omitempty"`
	Reason      string `json:"reason,omitempty"`
	EventID     string `json:"event_id"`
	RunID       string `json:"run_id,omitempty"`
	ExecutionID string `json:"execution_id,omitempty"`
	RunStatus   string `json:"run_status,omitempty"`
	Duplicates  int64  `json:"duplicates,omitempty"`
	Attempts    int64  `json:"attempts,omitempty"`
	FirstAt     int64  `json:"first_at,omitempty"`
	LastAt      int64  `json:"last_at,omitempty"`
	ClosedAt    int64  `json:"closed_at,omitempty"`
	Detail      string `json:"detail,omitempty"`
}

type MCPEventOrigin struct {
	RootRunID, SubscriptionID, GrantID, OwnerID, AccountID string
}

type MCPEventStage struct {
	SubscriptionID, GrantID, OwnerID, AccountID, RunID, Path string
}

func initMCPEventSchema(db *sql.DB) error {
	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	_, err = tx.Exec(`
CREATE TABLE IF NOT EXISTS mcp_event_settings(
 singleton INTEGER PRIMARY KEY CHECK(singleton=1), enabled INTEGER NOT NULL DEFAULT 0, epoch INTEGER NOT NULL);
INSERT INTO mcp_event_settings VALUES(1,0,1) ON CONFLICT(singleton) DO NOTHING;
CREATE TABLE IF NOT EXISTS mcp_event_grants(
 id TEXT PRIMARY KEY, owner_id TEXT NOT NULL, account_id TEXT NOT NULL, owner BLOB, source_name TEXT NOT NULL,
 source_fingerprint TEXT NOT NULL,label TEXT NOT NULL DEFAULT '', identity_mode TEXT NOT NULL, revoked INTEGER NOT NULL DEFAULT 0);
CREATE INDEX IF NOT EXISTS mcp_event_grant_scope ON mcp_event_grants(owner_id,account_id);
CREATE UNIQUE INDEX IF NOT EXISTS mcp_event_active_grant ON mcp_event_grants(owner_id,account_id,source_name,source_fingerprint,identity_mode) WHERE revoked=0;
CREATE TABLE IF NOT EXISTS mcp_event_subscriptions(
 id TEXT PRIMARY KEY,grant_id TEXT NOT NULL REFERENCES mcp_event_grants(id), event_name TEXT NOT NULL,arguments BLOB NOT NULL,
 agent_id TEXT NOT NULL,workflow_id TEXT NOT NULL REFERENCES agent_workflow_definitions(id),version_id TEXT NOT NULL,mapping BLOB NOT NULL,
 enabled INTEGER NOT NULL DEFAULT 0,state TEXT NOT NULL DEFAULT 'draft',last_reason TEXT NOT NULL DEFAULT '',revision INTEGER NOT NULL DEFAULT 1,
 generation INTEGER NOT NULL DEFAULT 0,checkpoint_revision INTEGER NOT NULL DEFAULT 0,cursor TEXT,updated_at INTEGER NOT NULL,checkpoint_at INTEGER NOT NULL DEFAULT 0);
CREATE INDEX IF NOT EXISTS mcp_event_enabled_sub ON mcp_event_subscriptions(enabled,grant_id);
CREATE INDEX IF NOT EXISTS mcp_event_grant_sub ON mcp_event_subscriptions(grant_id,id);
CREATE TABLE IF NOT EXISTS mcp_event_create_requests(owner_id TEXT NOT NULL,account_id TEXT NOT NULL,request_id TEXT NOT NULL,
 fingerprint TEXT NOT NULL,subscription_id TEXT NOT NULL REFERENCES mcp_event_subscriptions(id), PRIMARY KEY(owner_id,account_id,request_id));
CREATE TABLE IF NOT EXISTS mcp_event_run_origins(run_id TEXT PRIMARY KEY REFERENCES agent_workflow_runs(id),root_run_id TEXT NOT NULL REFERENCES agent_workflow_runs(id),
 subscription_id TEXT NOT NULL REFERENCES mcp_event_subscriptions(id));
CREATE INDEX IF NOT EXISTS mcp_event_origin_sub ON mcp_event_run_origins(subscription_id,run_id);
CREATE TABLE IF NOT EXISTS mcp_event_history(id INTEGER PRIMARY KEY AUTOINCREMENT,subscription_id TEXT REFERENCES mcp_event_subscriptions(id),
 grant_id TEXT REFERENCES mcp_event_grants(id),at INTEGER NOT NULL,kind TEXT NOT NULL,actor TEXT NOT NULL,reason TEXT NOT NULL,event_id TEXT NOT NULL);
CREATE INDEX IF NOT EXISTS mcp_event_scope_history ON mcp_event_history(subscription_id,id DESC);
CREATE TABLE IF NOT EXISTS mcp_event_replay_evidence(grant_id TEXT PRIMARY KEY REFERENCES mcp_event_grants(id),verified_at INTEGER NOT NULL,retention TEXT NOT NULL);
CREATE TABLE IF NOT EXISTS mcp_event_http_fingerprints(grant_id TEXT PRIMARY KEY REFERENCES mcp_event_grants(id),fingerprint TEXT NOT NULL);
CREATE TABLE IF NOT EXISTS mcp_event_stages(run_id TEXT PRIMARY KEY,path TEXT NOT NULL UNIQUE,subscription_id TEXT NOT NULL REFERENCES mcp_event_subscriptions(id));
`)
	if err != nil {
		return err
	}
	if err = initMCPEventHistory(tx); err != nil {
		return err
	}
	if err = migrateMCPEventSources(tx); err != nil {
		return err
	}
	return tx.Commit()
}

func mcpEventScanErr(err error) error {
	if errors.Is(err, sql.ErrNoRows) {
		return ErrNotFound
	}
	return err
}

func mcpEventLog(tx *sql.Tx, subID, grantID, kind, actor, reason, eventID string) error {
	return mcpEventLogDetail(tx, subID, grantID, kind, actor, reason, eventID, "")
}

// An open reconnect row keeps the latest reason and detail, so repeated
// failures stay one row that still says what went wrong last.
func mcpEventLogDetail(tx *sql.Tx, subID, grantID, kind, actor, reason, eventID, detail string) error {
	stamp := now()
	if kind == "reconnecting" {
		_, err := tx.Exec(`INSERT INTO mcp_event_history(subscription_id,grant_id,at,kind,actor,reason,event_id,attempts,last_at,detail)
 VALUES(?,?,?,'reconnecting','',?,'',1,?,?) ON CONFLICT(subscription_id) WHERE kind='reconnecting' AND closed_at=0
 DO UPDATE SET attempts=attempts+1,last_at=excluded.last_at,reason=excluded.reason,detail=excluded.detail`, subID, grantID, stamp, reason, stamp, detail)
		return err
	}
	_, err := tx.Exec(`INSERT INTO mcp_event_history(subscription_id,grant_id,at,kind,actor,reason,event_id,detail)
 SELECT NULLIF(?,''),NULLIF(?,''),?,?,?,?,?,? WHERE ? NOT IN ('connecting','active')
 OR NOT EXISTS(SELECT 1 FROM mcp_event_history WHERE subscription_id=? AND kind='reconnecting' AND closed_at=0)`, subID, grantID, stamp, kind, actor, reason, eventID, detail, kind, subID)
	return err
}

func (s *Store) MCPEventSettings() (MCPEventSettings, error) {
	var settings MCPEventSettings
	var nextGC int64
	err := s.db.QueryRow("SELECT enabled,epoch,next_at FROM mcp_event_settings JOIN mcp_event_history_gc USING(singleton) WHERE singleton=1").Scan(&settings.Enabled, &settings.Epoch, &nextGC)
	if err == nil && now() >= nextGC {
		err = s.pruneEventDiagnosticsIfDue()
	}
	return settings, err
}

func (s *Store) MCPSetEventEnabled(enabled bool, actor string) (MCPEventSettings, error) {
	var result MCPEventSettings
	tx, err := s.db.Begin()
	if err != nil {
		return result, err
	}
	defer tx.Rollback()
	err = tx.QueryRow("SELECT enabled,epoch FROM mcp_event_settings WHERE singleton=1").Scan(&result.Enabled, &result.Epoch)
	if err != nil || enabled == result.Enabled {
		return result, err
	}
	result.Enabled = enabled
	result.Epoch++
	if _, err = tx.Exec("UPDATE mcp_event_settings SET enabled=?,epoch=? WHERE singleton=1", enabled, result.Epoch); err != nil {
		return result, err
	}
	if _, err = tx.Exec(`UPDATE mcp_event_subscriptions SET generation=generation+1,state=CASE WHEN (SELECT source_disabled FROM mcp_event_grants g WHERE g.id=grant_id) THEN 'source_disabled' WHEN ? THEN 'pending' ELSE 'disabled' END,updated_at=? WHERE enabled=1 AND grant_id IN (SELECT id FROM mcp_event_grants WHERE revoked=0)`, enabled, now()); err != nil {
		return result, err
	}
	kind := "global_disabled"
	if enabled {
		kind = "global_enabled"
	}
	if err = mcpEventLog(tx, "", "", kind, actor, "", ""); err != nil {
		return result, err
	}
	return result, tx.Commit()
}

const eventFingerprint = `COALESCE((SELECT f.fingerprint FROM mcp_event_http_fingerprints f WHERE f.grant_id=mcp_event_grants.id),source_fingerprint)`
const eventGrantCols = "id,owner_id,account_id,owner,source_name," + eventFingerprint + ",label,identity_mode,revoked,source_disabled,revoke_reason"

func scanEventGrant(row rowScanner) (MCPEventGrant, error) {
	var g MCPEventGrant
	var raw []byte
	err := row.Scan(&g.ID, &g.OwnerID, &g.AccountID, &raw, &g.SourceName, &g.SourceFingerprint, &g.Label, &g.IdentityMode, &g.Revoked, &g.SourceDisabled, &g.RevokeReason)
	g.Owner = raw
	return g, mcpEventScanErr(err)
}
func (s *Store) MCPEventGrant(id string) (MCPEventGrant, error) {
	return scanEventGrant(s.db.QueryRow("SELECT "+eventGrantCols+" FROM mcp_event_grants WHERE id=?", id))
}
func (s *Store) MCPEventGrants(ownerID, accountID string) ([]MCPEventGrant, error) {
	where := ""
	var args []any
	if ownerID != "" || accountID != "" {
		where = " WHERE owner_id=? AND account_id=?"
		args = []any{ownerID, accountID}
	}
	rows, err := s.db.Query("SELECT "+eventGrantCols+" FROM mcp_event_grants"+where+" ORDER BY source_name,id", args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	list := []MCPEventGrant{}
	for rows.Next() {
		g, err := scanEventGrant(rows)
		if err != nil {
			return nil, err
		}
		list = append(list, g)
	}
	return list, rows.Err()
}

func (s *Store) MCPCreateEventGrant(g MCPEventGrant, actor string) (MCPEventGrant, error) {
	if !validText(g.OwnerID, 512, true) || !validText(g.AccountID, 512, true) || !validText(g.SourceName, 256, true) || !validText(g.SourceFingerprint, 512, true) || !validText(g.Label, 256, false) || !validText(g.IdentityMode, 128, true) || len(g.Owner) > 4096 || len(g.Owner) > 0 && !json.Valid(g.Owner) {
		return g, ErrConflict
	}
	tx, err := s.db.Begin()
	if err != nil {
		return g, err
	}
	defer tx.Rollback()
	old, err := scanEventGrant(tx.QueryRow("SELECT "+eventGrantCols+" FROM mcp_event_grants WHERE owner_id=? AND account_id=? AND source_name=? AND "+eventFingerprint+"=? AND identity_mode=? AND revoked=0 ORDER BY id LIMIT 1", g.OwnerID, g.AccountID, g.SourceName, g.SourceFingerprint, g.IdentityMode))
	if err == nil {
		return old, nil
	}
	if !errors.Is(err, ErrNotFound) {
		return g, err
	}
	g.ID, err = randomID()
	if err != nil {
		return g, err
	}
	g.Revoked, g.SourceDisabled, g.RevokeReason = false, false, ""
	_, err = tx.Exec("INSERT INTO mcp_event_grants(id,owner_id,account_id,owner,source_name,source_fingerprint,label,identity_mode,revoked,source_disabled,revoke_reason) VALUES(?,?,?,?,?,?,?,?,0,0,'')", g.ID, g.OwnerID, g.AccountID, []byte(g.Owner), g.SourceName, g.SourceFingerprint, g.Label, g.IdentityMode)
	if err != nil {
		return g, err
	}
	if err = mcpEventLog(tx, "", g.ID, "grant_created", actor, "", ""); err != nil {
		return g, err
	}
	if err = reauthorizeMCPEventSubscriptions(tx, g, actor); err != nil {
		return g, err
	}
	return g, tx.Commit()
}

func revokeEventGrant(tx *sql.Tx, id, actor string) error {
	res, err := tx.Exec("UPDATE mcp_event_grants SET revoked=1,revoke_reason='grant_revoked' WHERE id=? AND (revoked=0 OR revoke_reason='source_or_identity_changed')", id)
	if err != nil {
		return err
	}
	n, err := res.RowsAffected()
	if err != nil || n == 0 {
		return err
	}
	if _, err = tx.Exec(`INSERT INTO mcp_event_history(subscription_id,grant_id,at,kind,actor,reason,event_id)
 SELECT id,grant_id,?,'revoked',?,'grant_revoked','' FROM mcp_event_subscriptions WHERE grant_id=? AND state<>'archived'`, now(), actor, id); err != nil {
		return err
	}
	if _, err = tx.Exec(`UPDATE mcp_event_subscriptions SET enabled=0,state='revoked',last_reason='grant_revoked',revision=revision+1,generation=generation+1,updated_at=? WHERE grant_id=? AND state<>'archived'`, now(), id); err != nil {
		return err
	}
	return mcpEventLog(tx, "", id, "grant_revoked", actor, "", "")
}
func (s *Store) MCPRevokeEventGrant(id, actor string) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err = scanEventGrant(tx.QueryRow("SELECT "+eventGrantCols+" FROM mcp_event_grants WHERE id=?", id)); err != nil {
		return err
	}
	if err = revokeEventGrant(tx, id, actor); err != nil {
		return err
	}
	return tx.Commit()
}
func (s *Store) MCPRevokeEventAccount(ownerID, accountID, actor string) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	rows, err := tx.Query("SELECT id FROM mcp_event_grants WHERE owner_id=? AND account_id=? AND (revoked=0 OR revoke_reason='source_or_identity_changed')", ownerID, accountID)
	if err != nil {
		return err
	}
	var ids []string
	for rows.Next() {
		var id string
		if err = rows.Scan(&id); err != nil {
			rows.Close()
			return err
		}
		ids = append(ids, id)
	}
	if err = rows.Err(); err != nil {
		rows.Close()
		return err
	}
	if err = rows.Close(); err != nil {
		return err
	}
	for _, id := range ids {
		if err = revokeEventGrant(tx, id, actor); err != nil {
			return err
		}
	}
	return tx.Commit()
}

const eventSubSelect = `SELECT s.id,g.owner_id,g.account_id,s.grant_id,s.event_name,s.arguments,s.agent_id,s.workflow_id,s.version_id,s.mapping,
 s.enabled,s.state,s.last_reason,s.revision,s.generation,s.checkpoint_revision,s.cursor,s.updated_at,s.checkpoint_at,CASE WHEN s.state='blocked_mapping' THEN s.blocked_event_id END
 FROM mcp_event_subscriptions s JOIN mcp_event_grants g ON g.id=s.grant_id`

func scanEventSub(row rowScanner) (MCPEventSubscription, error) {
	var sub MCPEventSubscription
	var args, mapping []byte
	err := row.Scan(&sub.ID, &sub.OwnerID, &sub.AccountID, &sub.GrantID, &sub.EventName, &args, &sub.AgentID, &sub.WorkflowID, &sub.VersionID, &mapping, &sub.Enabled, &sub.State, &sub.LastReason, &sub.Revision, &sub.Generation, &sub.CheckpointRevision, &sub.Cursor, &sub.UpdatedAt, &sub.LastCheckpointAt, &sub.BlockedEventID)
	if err != nil {
		return sub, mcpEventScanErr(err)
	}
	sub.Arguments = args
	err = json.Unmarshal(mapping, &sub.Mapping)
	return sub, err
}
func eventSub(q queryer, owner, account, id string) (MCPEventSubscription, error) {
	return scanEventSub(q.QueryRow(eventSubSelect+" WHERE g.owner_id=? AND g.account_id=? AND s.id=?", owner, account, id))
}
func (s *Store) MCPEventSubscription(ownerID, accountID, id string) (MCPEventSubscription, error) {
	return eventSub(s.db, ownerID, accountID, id)
}
func (s *Store) listEventSubs(where string, args ...any) ([]MCPEventSubscription, error) {
	rows, err := s.db.Query(eventSubSelect+where+" ORDER BY s.updated_at DESC,s.id", args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	list := []MCPEventSubscription{}
	for rows.Next() {
		item, err := scanEventSub(rows)
		if err != nil {
			return nil, err
		}
		list = append(list, item)
	}
	return list, rows.Err()
}
func (s *Store) MCPEventSubscriptions(ownerID, accountID string) ([]MCPEventSubscription, error) {
	list, err := s.listEventSubs(" WHERE g.owner_id=? AND g.account_id=?", ownerID, accountID)
	if err != nil {
		return nil, err
	}
	// The card says what went wrong with the state it shows: the newest row of
	// that state and reason. Only the account listing pays for this lookup.
	for i := range list {
		if list[i].LastReason == "" {
			continue
		}
		err = s.db.QueryRow(`SELECT detail FROM mcp_event_history WHERE subscription_id=? AND kind=? AND reason=? ORDER BY id DESC LIMIT 1`,
			list[i].ID, list[i].State, list[i].LastReason).Scan(&list[i].LastDetail)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return nil, err
		}
	}
	return list, nil
}
func (s *Store) MCPEventRunnable() ([]MCPEventSubscription, error) {
	return s.listEventSubs(" WHERE s.enabled=1 AND g.revoked=0 AND g.source_disabled=0 AND (SELECT enabled FROM mcp_event_settings WHERE singleton=1)=1")
}

func canonicalEventArgs(raw json.RawMessage) (json.RawMessage, error) {
	if len(raw) == 0 {
		return json.RawMessage("{}"), nil
	}
	if len(raw) > 65536 || !json.Valid(raw) {
		return nil, ErrConflict
	}
	var object map[string]any
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	if err := dec.Decode(&object); err != nil || object == nil {
		return nil, ErrConflict
	}
	return json.Marshal(object)
}

func checkEventMapping(q queryer, sub MCPEventSubscription) ([]byte, error) {
	d, err := awGet(q, sub.OwnerID, sub.AgentID, sub.WorkflowID)
	if err != nil {
		return nil, err
	}
	if d.Archived || d.Deleted || d.EnabledVersion == "" || d.EnabledVersion != sub.VersionID {
		return nil, fmt.Errorf("%w: workflow version is not enabled", ErrConflict)
	}
	snapshot, err := awStoredVersion(q, sub.WorkflowID, sub.VersionID)
	if err != nil {
		return nil, err
	}
	if snapshot.OwnerID != sub.OwnerID || snapshot.AgentID != sub.AgentID || snapshot.ID != sub.WorkflowID || snapshot.EffectiveStartMode() != af.StartDataflow {
		return nil, ErrConflict
	}
	declared := make(map[string]bool, len(snapshot.Inputs))
	for _, field := range snapshot.Inputs {
		declared[field.Key] = true
		if _, ok := sub.Mapping[field.Key]; field.Required && field.Default == "" && !ok {
			return nil, fmt.Errorf("%w: missing required mapping %s", ErrConflict, field.Key)
		}
	}
	for field, path := range sub.Mapping {
		if !declared[field] || !validText(path, 4096, true) || !(path == "/data" || strings.HasPrefix(path, "/data/") || path == "/eventId" || path == "/name" || path == "/timestamp") {
			return nil, fmt.Errorf("%w: invalid mapping for %s", ErrConflict, field)
		}
		for i := 0; i < len(path); i++ {
			if path[i] == '~' {
				if i+1 >= len(path) || (path[i+1] != '0' && path[i+1] != '1') {
					return nil, ErrConflict
				}
				i++
			}
		}
	}
	if sub.Mapping == nil {
		return []byte("{}"), nil
	}
	return json.Marshal(sub.Mapping)
}

func (s *Store) MCPCreateSubscription(sub MCPEventSubscription, requestID string) (MCPEventSubscription, error) {
	if !validText(requestID, 128, true) || !validText(sub.EventName, 256, true) || awScope(sub.OwnerID, sub.AgentID) != nil {
		return sub, ErrConflict
	}
	args, err := canonicalEventArgs(sub.Arguments)
	if err != nil {
		return sub, err
	}
	mapping := sub.Mapping
	if mapping == nil {
		mapping = map[string]string{}
	}
	intent, err := json.Marshal(struct {
		Grant, Event, Agent, Workflow, Version string
		Arguments                              json.RawMessage
		Mapping                                map[string]string
	}{sub.GrantID, sub.EventName, sub.AgentID, sub.WorkflowID, sub.VersionID, args, mapping})
	if err != nil {
		return sub, err
	}
	fp := digest(intent, nil)
	tx, err := s.db.Begin()
	if err != nil {
		return sub, err
	}
	defer tx.Rollback()
	var prior, subID string
	err = tx.QueryRow("SELECT fingerprint,subscription_id FROM mcp_event_create_requests WHERE owner_id=? AND account_id=? AND request_id=?", sub.OwnerID, sub.AccountID, requestID).Scan(&prior, &subID)
	if err == nil {
		if prior != fp {
			return sub, ErrConflict
		}
		return eventSub(tx, sub.OwnerID, sub.AccountID, subID)
	}
	if err != sql.ErrNoRows {
		return sub, err
	}
	var allowed bool
	err = tx.QueryRow("SELECT NOT revoked FROM mcp_event_grants WHERE id=? AND owner_id=? AND account_id=?", sub.GrantID, sub.OwnerID, sub.AccountID).Scan(&allowed)
	if err != nil {
		return sub, mcpEventScanErr(err)
	}
	if !allowed {
		return sub, ErrConflict
	}
	encoded, err := checkEventMapping(tx, sub)
	if err != nil {
		return sub, err
	}
	id, err := randomID()
	if err != nil {
		return sub, err
	}
	_, err = tx.Exec(`INSERT INTO mcp_event_subscriptions(id,grant_id,event_name,arguments,agent_id,workflow_id,version_id,mapping,updated_at) VALUES(?,?,?,?,?,?,?,?,?)`, id, sub.GrantID, sub.EventName, []byte(args), sub.AgentID, sub.WorkflowID, sub.VersionID, encoded, now())
	if err != nil {
		return sub, err
	}
	if _, err = tx.Exec("INSERT INTO mcp_event_create_requests VALUES(?,?,?,?,?)", sub.OwnerID, sub.AccountID, requestID, fp, id); err != nil {
		return sub, err
	}
	if err = mcpEventLog(tx, id, sub.GrantID, "created", sub.AccountID, "", ""); err != nil {
		return sub, err
	}
	sub, err = eventSub(tx, sub.OwnerID, sub.AccountID, id)
	if err != nil {
		return sub, err
	}
	return sub, tx.Commit()
}

func (s *Store) MCPUpdateSubscription(sub MCPEventSubscription, expected int64) (MCPEventSubscription, error) {
	tx, err := s.db.Begin()
	if err != nil {
		return sub, err
	}
	defer tx.Rollback()
	old, err := eventSub(tx, sub.OwnerID, sub.AccountID, sub.ID)
	if err != nil {
		return sub, err
	}
	args, err := canonicalEventArgs(sub.Arguments)
	if err != nil {
		return sub, err
	}
	if old.Revision != expected || old.State == "archived" || old.State == "revoked" || old.GrantID != sub.GrantID || old.EventName != sub.EventName || !bytes.Equal(old.Arguments, args) || old.AgentID != sub.AgentID || old.WorkflowID != sub.WorkflowID {
		return sub, ErrConflict
	}
	raw, err := checkEventMapping(tx, sub)
	if err != nil {
		return sub, err
	}
	_, err = tx.Exec(`UPDATE mcp_event_subscriptions SET mapping=?,version_id=?,revision=revision+1,generation=generation+1,state=CASE WHEN enabled THEN 'pending' ELSE 'paused' END,last_reason='',updated_at=? WHERE id=?`, raw, sub.VersionID, now(), sub.ID)
	if err != nil {
		return sub, err
	}
	if err = mcpEventLog(tx, sub.ID, sub.GrantID, "edited", sub.AccountID, "", ""); err != nil {
		return sub, err
	}
	sub, err = eventSub(tx, sub.OwnerID, sub.AccountID, sub.ID)
	if err != nil {
		return sub, err
	}
	return sub, tx.Commit()
}

// Reserve a reader slot when the account enables the binding. Otherwise an
// enabled binding could silently wait forever behind busy long-lived streams.
func eventReaderCapacity(tx *sql.Tx, sub MCPEventSubscription) error {
	var all, owned, source int
	err := tx.QueryRow(`SELECT count(*),
	 count(*) FILTER (WHERE g.owner_id=? AND g.account_id=?),
	 count(*) FILTER (WHERE g.source_name=(SELECT source_name FROM mcp_event_grants WHERE id=?))
	 FROM mcp_event_subscriptions s JOIN mcp_event_grants g ON g.id=s.grant_id
	 WHERE s.enabled=1 AND g.revoked=0 AND s.id<>?`, sub.OwnerID, sub.AccountID, sub.GrantID, sub.ID).Scan(&all, &owned, &source)
	if err != nil {
		return err
	}
	if all >= MCPEventMaxReaders || owned >= MCPEventMaxAccountReaders || source >= MCPEventMaxSourceReaders {
		return ErrMCPEventCapacity
	}
	return nil
}

func (s *Store) MCPControlSubscription(ownerID, accountID, id, action string, expected int64) (MCPEventSubscription, error) {
	var sub MCPEventSubscription
	tx, err := s.db.Begin()
	if err != nil {
		return sub, err
	}
	defer tx.Rollback()
	sub, err = eventSub(tx, ownerID, accountID, id)
	if err != nil {
		return sub, err
	}
	if sub.Revision != expected || sub.State == "archived" || (sub.State == "revoked" && action != "archive") {
		return sub, ErrConflict
	}
	enabled := false
	var state string
	switch action {
	case "enable", "resume":
		if err = eventMayResume(tx, sub); err != nil {
			return sub, err
		}
		enabled, state = true, "pending"
	case "pause":
		state = "paused"
	case "archive":
		state = "archived"
	default:
		return sub, ErrConflict
	}
	_, err = tx.Exec(`UPDATE mcp_event_subscriptions SET enabled=?,state=?,last_reason='',revision=revision+1,generation=generation+1,updated_at=? WHERE id=?`, enabled, state, now(), id)
	if err != nil {
		return sub, err
	}
	if err = mcpEventLog(tx, id, sub.GrantID, action, accountID, "", ""); err != nil {
		return sub, err
	}
	sub, err = eventSub(tx, ownerID, accountID, id)
	if err != nil {
		return sub, err
	}
	return sub, tx.Commit()
}

func eventReadAllowed(q queryer, id string) (MCPEventSubscription, error) {
	sub, err := scanEventSub(q.QueryRow(eventSubSelect+" WHERE s.id=? AND s.enabled=1 AND g.revoked=0 AND g.source_disabled=0 AND (SELECT enabled FROM mcp_event_settings WHERE singleton=1)=1", id))
	if errors.Is(err, ErrNotFound) {
		return sub, ErrConflict
	}
	return sub, err
}
func (s *Store) MCPBeginEventReader(id string) (MCPEventSubscription, error) {
	var sub MCPEventSubscription
	tx, err := s.db.Begin()
	if err != nil {
		return sub, err
	}
	defer tx.Rollback()
	sub, err = eventReadAllowed(tx, id)
	if err != nil {
		return sub, err
	}
	if _, err = tx.Exec("UPDATE mcp_event_subscriptions SET generation=generation+1,state='connecting',updated_at=? WHERE id=?", now(), id); err != nil {
		return sub, err
	}
	if err = mcpEventLog(tx, id, sub.GrantID, "connecting", "", "", ""); err != nil {
		return sub, err
	}
	sub, err = eventSub(tx, sub.OwnerID, sub.AccountID, id)
	if err != nil {
		return sub, err
	}
	return sub, tx.Commit()
}

// Each stream serially supplies its latest returned checkpoint revision.
// The immediate write transaction excludes edits, global shutdown and other readers.
func eventReader(q queryer, want MCPEventSubscription) (MCPEventSubscription, error) {
	current, err := eventReadAllowed(q, want.ID)
	if err != nil {
		return current, err
	}
	if want.OwnerID != current.OwnerID || want.AccountID != current.AccountID || want.Generation != current.Generation || want.Revision != current.Revision || want.CheckpointRevision != current.CheckpointRevision {
		return current, conflictBecause("绑定刚被改过")
	}
	return current, nil
}

func eventPosition(tx *sql.Tx, sub MCPEventSubscription, cursor *string, kind string, truncated bool) (MCPEventSubscription, error) {
	if cursor != nil && len(*cursor) > 256<<10 {
		return sub, ErrConflict
	}
	// A rejected occurrence can share a batch watermark with a later sibling.
	// Count every redelivery in its receipt, but wait for a healthy frame to
	// advance; a second disconnect immediately after this skip is recoverable.
	if kind == "skipped" && cursor != nil {
		return sub, nil
	}
	if truncated && cursor != nil {
		if err := mcpEventLog(tx, sub.ID, sub.GrantID, "gap", "", "truncated", ""); err != nil {
			return sub, err
		}
	}
	stamp := now()
	var err error
	if cursor == nil {
		reason := "replay_unavailable"
		if sub.Cursor != nil {
			if err = mcpEventLog(tx, sub.ID, sub.GrantID, "gap", "", "replay_lost", ""); err != nil {
				return sub, err
			}
		}
		_, err = tx.Exec(`UPDATE mcp_event_subscriptions SET enabled=0,state='replay_unavailable',last_reason=?,revision=revision+1,generation=generation+1,checkpoint_revision=checkpoint_revision+1,updated_at=? WHERE id=?`, reason, stamp, sub.ID)
		if err == nil {
			err = mcpEventLog(tx, sub.ID, sub.GrantID, "replay_unavailable", "", reason, "")
		}
	} else {
		_, err = tx.Exec(`UPDATE mcp_event_subscriptions SET state='active',last_reason='',cursor=?,checkpoint_revision=checkpoint_revision+1,updated_at=?,checkpoint_at=? WHERE id=?`, *cursor, stamp, stamp, sub.ID)
		if err == nil && (kind != "active" || sub.Cursor != nil && *sub.Cursor != *cursor) {
			err = closeEventReconnect(tx, sub.ID, stamp)
		}
		if err == nil && kind == "active" && sub.State != "active" {
			err = mcpEventLog(tx, sub.ID, sub.GrantID, "active", "", "", "")
		}
	}
	if err != nil {
		return sub, err
	}
	return eventSub(tx, sub.OwnerID, sub.AccountID, sub.ID)
}

func (s *Store) MCPEventCheckpoint(sub MCPEventSubscription, cursor *string, kind string, truncated bool) (MCPEventSubscription, error) {
	if kind != "active" && kind != "heartbeat" || truncated && kind != "active" {
		return sub, ErrConflict
	}
	tx, err := s.db.Begin()
	if err != nil {
		return sub, err
	}
	defer tx.Rollback()
	sub, err = eventReader(tx, sub)
	if err != nil {
		return sub, err
	}
	if kind == "heartbeat" && sub.State != "active" {
		return sub, ErrConflict
	}
	sub, err = eventPosition(tx, sub, cursor, kind, truncated)
	if err != nil {
		return sub, err
	}
	return sub, tx.Commit()
}

func (s *Store) MCPEventReaderState(sub MCPEventSubscription, state, reason, eventID, detail string, stop bool) error {
	if !validText(state, 64, true) || !validText(reason, 2048, false) || !validMCPEventID(eventID) || !validText(detail, 2048, false) {
		return ErrConflict
	}
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	sub, err = eventReader(tx, sub)
	if err != nil {
		return err
	}
	if stop {
		_, err = tx.Exec(`UPDATE mcp_event_subscriptions SET enabled=0,state=?,last_reason=?,blocked_event_id=CASE WHEN ?='blocked_mapping' THEN ? END,revision=revision+1,generation=generation+1,updated_at=? WHERE id=?`, state, reason, state, eventID, now(), sub.ID)
	} else if state == "stream_error" {
		_, err = tx.Exec("UPDATE mcp_event_subscriptions SET last_reason=?,updated_at=? WHERE id=?", reason, now(), sub.ID)
	} else {
		_, err = tx.Exec("UPDATE mcp_event_subscriptions SET state=?,last_reason=?,updated_at=? WHERE id=?", state, reason, now(), sub.ID)
	}
	if err != nil {
		return err
	}
	if err = mcpEventLogDetail(tx, sub.ID, sub.GrantID, state, "", reason, eventID, detail); err != nil {
		return err
	}
	return tx.Commit()
}

// An event ID is an opaque JSON string, including whitespace and U+0000.
// SQLite stores its full value using its default binary collation.
func validMCPEventID(id string) bool { return len(id) <= 65536 && utf8.ValidString(id) }

func eventReceipt(q queryer, subscriptionID, eventID string) (MCPEventReceipt, error) {
	var receipt MCPEventReceipt
	err := q.QueryRow(`SELECT subscription_id,event_id,coalesce(run_id,''),coalesce(execution_id,''),version_id,revision,at,duplicates,outcome,actor,reason FROM mcp_event_receipts WHERE subscription_id=? AND event_id=?`, subscriptionID, eventID).Scan(&receipt.SubscriptionID, &receipt.EventID, &receipt.RunID, &receipt.ExecutionID, &receipt.VersionID, &receipt.Revision, &receipt.At, &receipt.Duplicates, &receipt.Outcome, &receipt.Actor, &receipt.Reason)
	return receipt, mcpEventScanErr(err)
}
func (s *Store) MCPEventReceipt(subscriptionID, eventID string) (MCPEventReceipt, error) {
	return eventReceipt(s.db, subscriptionID, eventID)
}

func (s *Store) AWAdmitMCPEvent(sub MCPEventSubscription, eventID string, cursor *string, prepared *af.Run) (MCPEventSubscription, MCPEventReceipt, bool, error) {
	var receipt MCPEventReceipt
	if !validMCPEventID(eventID) {
		return sub, receipt, false, conflictBecause("事件 ID 无效")
	}
	// Preparation can include a large frozen definition and resource manifest.
	// Validate outside the write lock; an existing receipt wins even if a
	// competing reader prepared its candidate using a different mapping.
	var run af.Run
	var runErr error
	if prepared != nil {
		run, runErr = normalizeAWRun(*prepared)
	}
	tx, err := s.db.Begin()
	if err != nil {
		return sub, receipt, false, err
	}
	defer tx.Rollback()
	sub, err = eventReader(tx, sub)
	if err != nil {
		return sub, receipt, false, err
	}
	if sub.State != "active" || sub.Cursor == nil {
		return sub, receipt, false, conflictBecause("绑定不在监听中")
	}
	receipt, err = eventReceipt(tx, sub.ID, eventID)
	reused := err == nil
	if reused {
		_, err = tx.Exec("UPDATE mcp_event_receipts SET duplicates=duplicates+1 WHERE subscription_id=? AND event_id=?", sub.ID, eventID)
		receipt.Duplicates++
	} else if errors.Is(err, ErrNotFound) {
		if prepared == nil || prepared.OwnerID != sub.OwnerID || prepared.AgentID != sub.AgentID || prepared.WorkflowID != sub.WorkflowID || prepared.VersionID != sub.VersionID || prepared.Trial || prepared.FromSaved || prepared.RetryOf != "" || prepared.SourceSessionID != "" || len(prepared.Files) != 0 {
			return sub, receipt, false, conflictBecause("准备好的运行和绑定对不上")
		}
		if runErr != nil {
			return sub, receipt, false, runErr
		}
		var execution Run
		execution, err = awAdmitTx(tx, run, "mcp_event")
		if err != nil {
			return sub, receipt, false, err
		}
		receipt = MCPEventReceipt{Outcome: "admitted", SubscriptionID: sub.ID, EventID: eventID, RunID: run.ID, ExecutionID: execution.ID, VersionID: run.VersionID, Revision: sub.Revision, At: now()}
		_, err = tx.Exec("INSERT INTO mcp_event_receipts(subscription_id,event_id,run_id,execution_id,version_id,revision,at) VALUES(?,?,?,?,?,?,?)", sub.ID, eventID, run.ID, execution.ID, run.VersionID, sub.Revision, receipt.At)
		if err == nil {
			_, err = tx.Exec("INSERT INTO mcp_event_run_origins(run_id,root_run_id,subscription_id) VALUES(?,?,?)", run.ID, run.ID, sub.ID)
			if err == nil {
				_, err = tx.Exec("INSERT INTO mcp_event_origin_grants(root_run_id,grant_id) VALUES(?,?)", run.ID, sub.GrantID)
			}
		}
		if err == nil {
			err = mcpEventLog(tx, sub.ID, sub.GrantID, "admitted", "", "", eventID)
		}
		if err == nil {
			_, err = tx.Exec("DELETE FROM mcp_event_stages WHERE run_id=? AND subscription_id=?", run.ID, sub.ID)
		}
	}
	if err != nil {
		return sub, receipt, false, err
	}
	sub, err = eventPosition(tx, sub, cursor, receipt.Outcome, false)
	if err != nil {
		return sub, receipt, false, err
	}
	return sub, receipt, reused, tx.Commit()
}

func (s *Store) MCPEventHistory(ownerID, accountID, id string, before int64, limit int) ([]MCPEventLog, error) {
	if before < 0 || limit < 0 || limit > 200 {
		return nil, ErrConflict
	}
	if limit == 0 {
		limit = 50
	}
	if _, err := eventSub(s.db, ownerID, accountID, id); err != nil {
		return nil, err
	}
	rows, err := s.db.Query(`SELECT h.id,h.at,h.kind,h.actor,h.reason,h.event_id,coalesce(r.run_id,''),coalesce(r.execution_id,''),
 coalesce(json_extract(CAST(w.record AS TEXT),'$.status'),''),coalesce(r.duplicates,0),h.attempts,CASE WHEN h.attempts>0 THEN h.at ELSE 0 END,h.last_at,h.closed_at,h.detail
 FROM mcp_event_history h JOIN mcp_event_subscriptions s ON s.id=h.subscription_id JOIN mcp_event_grants g ON g.id=s.grant_id
 LEFT JOIN mcp_event_receipts r ON r.subscription_id=s.id AND r.event_id=h.event_id AND h.kind IN ('admitted','skipped')
 LEFT JOIN agent_workflow_runs w ON w.id=r.run_id WHERE s.id=? AND g.owner_id=? AND g.account_id=? AND (?=0 OR h.id<?)
 ORDER BY h.id DESC LIMIT ?`, id, ownerID, accountID, before, before, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []MCPEventLog{}
	for rows.Next() {
		var l MCPEventLog
		err := rows.Scan(&l.ID, &l.At, &l.Kind, &l.Actor, &l.Reason, &l.EventID, &l.RunID, &l.ExecutionID, &l.RunStatus, &l.Duplicates, &l.Attempts, &l.FirstAt, &l.LastAt, &l.ClosedAt, &l.Detail)
		if err != nil {
			return nil, err
		}
		out = append(out, l)
	}
	return out, rows.Err()
}

func (s *Store) MCPEventRunOrigin(runID string) (MCPEventOrigin, error) {
	var o MCPEventOrigin
	err := s.db.QueryRow(`SELECT o.root_run_id,o.subscription_id,g.id,g.owner_id,g.account_id FROM mcp_event_run_origins o
 JOIN mcp_event_origin_grants a ON a.root_run_id=o.root_run_id JOIN mcp_event_grants g ON g.id=a.grant_id WHERE o.run_id=?`, runID).Scan(&o.RootRunID, &o.SubscriptionID, &o.GrantID, &o.OwnerID, &o.AccountID)
	return o, mcpEventScanErr(err)
}
func (s *Store) MCPStageEventRun(sub MCPEventSubscription, runID, path string) error {
	if !validText(runID, 128, true) || !validText(path, 4096, true) {
		return ErrConflict
	}
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err = eventReader(tx, sub); err != nil {
		return err
	}
	if _, err = tx.Exec("INSERT INTO mcp_event_stages(run_id,path,subscription_id) VALUES(?,?,?)", runID, path, sub.ID); err != nil {
		return err
	}
	return tx.Commit()
}
func (s *Store) MCPEventStages() ([]MCPEventStage, error) {
	rows, err := s.db.Query(`SELECT z.subscription_id,s.grant_id,g.owner_id,g.account_id,z.run_id,z.path
 FROM mcp_event_stages z JOIN mcp_event_subscriptions s ON s.id=z.subscription_id JOIN mcp_event_grants g ON g.id=s.grant_id
 WHERE NOT EXISTS(SELECT 1 FROM agent_workflow_runs w WHERE w.id=z.run_id OR json_extract(CAST(w.record AS TEXT),'$.workspace')=z.path)`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []MCPEventStage{}
	for rows.Next() {
		var z MCPEventStage
		if err = rows.Scan(&z.SubscriptionID, &z.GrantID, &z.OwnerID, &z.AccountID, &z.RunID, &z.Path); err != nil {
			return nil, err
		}
		out = append(out, z)
	}
	return out, rows.Err()
}
func (s *Store) MCPForgetEventStage(runID string) error {
	_, err := s.db.Exec("DELETE FROM mcp_event_stages WHERE run_id=?", runID)
	return err
}

// MCPEventPending counts active logical workflows, including persisted approval waits.
func (s *Store) MCPEventPending(ownerID, accountID string) (int, error) {
	var count int
	err := s.db.QueryRow(`SELECT count(*) FROM mcp_event_run_origins o
 JOIN mcp_event_origin_grants a ON a.root_run_id=o.root_run_id JOIN mcp_event_grants g ON g.id=a.grant_id
 JOIN agent_workflow_runs w ON w.id=o.run_id WHERE g.owner_id=? AND g.account_id=? AND g.revoked=0
 AND json_extract(CAST(w.record AS TEXT),'$.status') IN ('queued','running','waiting_confirmation')`, ownerID, accountID).Scan(&count)
	return count, err
}

func (s *Store) MCPEventHasPreviousAccount(ownerID, accountID string) (bool, error) {
	var previous bool
	err := s.db.QueryRow("SELECT EXISTS(SELECT 1 FROM mcp_event_grants WHERE owner_id=? AND account_id<>?)", ownerID, accountID).Scan(&previous)
	return previous, err
}
func eventRunMayContinue(q queryer, runID string) error {
	var revoked bool
	err := q.QueryRow(`SELECT EXISTS(SELECT 1 FROM mcp_event_run_origins o JOIN mcp_event_origin_grants a ON a.root_run_id=o.root_run_id JOIN mcp_event_grants g ON g.id=a.grant_id WHERE o.run_id=? AND g.revoked=1)`, runID).Scan(&revoked)
	if err != nil {
		return err
	}
	if revoked {
		return fmt.Errorf("%w: event source authorization revoked", ErrConflict)
	}
	return nil
}

// Publishing a different version fences listeners even when the source is idle.
// Queued Runs keep the execution snapshot they already admitted.
func pauseMCPEventVersion(tx *sql.Tx, d af.Definition) error {
	const outdated = " WHERE workflow_id=? AND enabled=1 AND version_id<>?"
	stamp := now()
	_, err := tx.Exec(`INSERT INTO mcp_event_history(subscription_id,grant_id,at,kind,actor,reason,event_id)
 SELECT id,grant_id,?,'paused_version','','workflow_version_changed','' FROM mcp_event_subscriptions`+outdated, stamp, d.ID, d.EnabledVersion)
	if err != nil {
		return err
	}
	_, err = tx.Exec(`UPDATE mcp_event_subscriptions SET state='paused_version',last_reason='workflow_version_changed',
 enabled=0,generation=generation+1,revision=revision+1,updated_at=?`+outdated, stamp, d.ID, d.EnabledVersion)
	return err
}
