package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/yosukeno/pogo/computeruse/protocol"
	"github.com/yosukeno/pogo/llm"
	"github.com/yosukeno/pogo/tools"
)

// A rejection is a category only. Never copy faulty arguments, images, UI
// labels or model text into a diagnostic or repair message.
func computerDiagnostic(driver tools.ComputerController, category string) {
	if m, ok := driver.(interface{ ComputerDecisionDiagnostic(string) }); ok {
		m.ComputerDecisionDiagnostic(category)
	}
}

func computerDecisionFailure(driver tools.ComputerController, category string) error {
	computerDiagnostic(driver, category)
	return fmt.Errorf("%w/%s", errComputerDecision, category)
}

// Only terminal, uncommitted model proposals reach this hook. The session
// owns the lease and may invalidate this turn to request a fresh view.
func rejectedDecision(driver tools.ComputerController, st tools.ComputerState, category string) error {
	err := computerDecisionFailure(driver, category)
	if m, ok := driver.(interface {
		RejectedComputerDecision(tools.ComputerState, string)
	}); ok {
		m.RejectedComputerDecision(st, category)
	}
	return err
}

type proposalClock struct{ start, end time.Time }

func boundedDecision(clock *proposalClock, ctx context.Context, driver tools.ComputerController, st tools.ComputerState, client llm.Client,
	system string, prompt []llm.Message, schemas []llm.ToolSchema) (llm.Response, error) {
	_, _, structured := tools.LiteralTransferPlan(st)
	if structured {
		computerDiagnostic(driver, "structured")
	}
	var rejected llm.Response
	var repair *desktopRepair
	for attempt := 0; ; attempt++ {
		if err := ctx.Err(); err != nil {
			return llm.Response{}, err
		}
		requested := time.Now()
		delta := diveDeltas(ctx, driver, st, len(schemas) == 0)
		resp, err := client.Stream(ctx, system, prompt, schemas, delta)
		returned := time.Now()
		if monitor, ok := driver.(interface{ ComputerDecisionCompleted(time.Duration) }); ok && st.Realtime {
			monitor.ComputerDecisionCompleted(returned.Sub(requested))
		}
		report := computerDecisionReporter(driver, client, attempt+1, requested, returned, resp, err)
		if err != nil || ctx.Err() != nil {
			report(computerStreamFailure(ctx, err))
			if code := llm.ComputerRequestIssue(err); code != "" && ctx.Err() == nil {
				return llm.Response{}, computerDecisionFailure(driver, code)
			}
			if err == nil {
				err = ctx.Err()
			}
			return llm.Response{}, err
		}
		if attempt == 1 {
			// Include the rejected proposal in turn totals, never its content.
			resp.Usage.Input += rejected.Usage.Input
			resp.Usage.Output += rejected.Usage.Output
			resp.Usage.CacheRead += rejected.Usage.CacheRead
			resp.Usage.Reasoning += rejected.Usage.Reasoning
			resp.Timing.Total += rejected.Timing.Total
			resp.Timing.Attempts += rejected.Timing.Attempts
			resp.Timing.UsageReported = resp.Timing.UsageReported || rejected.Timing.UsageReported
		}
		if resp.StopReason == llm.StopAborted {
			report("cancelled", "aborted")
			return resp, nil
		}
		if resp.ProtocolIssue != nil {
			report("rejected", "protocol")
			return llm.Response{}, rejectedDecision(driver, st, "protocol")
		}
		if repair != nil && !repair.accepts(resp) {
			report("rejected", "repair_mismatch")
			return llm.Response{}, rejectedDecision(driver, st, "repair_mismatch")
		}
		prepared, code, issue := prepareComputerDecision(driver, st, resp, structured, len(schemas) == 0)
		if code == "" {
			if prepared.StopReason == llm.StopEndTurn {
				report("finish", "")
			} else {
				// prepareComputerDecision replaced the provider's ID with a
				// fresh local ID. Never use the raw response ID for correlation.
				report("accepted", "", prepared.Message.ToolCalls()[0].ID)
			}
			clock.start, clock.end = requested, returned
			return prepared, nil
		}
		if delta != nil {
			driver.(divePreviewer).DivePreview(ctx, "")
		}
		report("rejected", code)
		// The rejected operation is never executed. A separately attested
		// list can still answer the read portion of a compound request.
		if code == "action" && st.InventoryScope != "" && st.OneClick() && st.Phase == "react" && ctx.Err() == nil {
			if verifier, ok := driver.(interface {
				InventoryAfterRejection(tools.ComputerState) string
			}); ok {
				if answer := verifier.InventoryAfterRejection(st); answer != "" {
					computerDiagnostic(driver, code)
					resp.StopReason = llm.StopEndTurn
					resp.Message = llm.Message{Role: llm.RoleAssistant, Content: []llm.Block{{Type: llm.BlockText, Text: answer}}}
					clock.start, clock.end = requested, returned
					return resp, nil
				}
			}
		}
		// One same-image request at most. No tool was submitted for review.
		guard, ok := driver.(interface {
			AllowComputerCorrection(tools.ComputerState) bool
		})
		if attempt != 0 || issue == nil && !(structured && correctableValue(code)) ||
			!ok || ctx.Err() != nil || !guard.AllowComputerCorrection(st) {
			return llm.Response{}, rejectedDecision(driver, st, code)
		}
		if structured {
			// The transfer dashboard retains the rejected value category even
			// after successful correction. This never triggers a new turn.
			computerDiagnostic(driver, code)
		}
		computerDiagnostic(driver, "correction")
		rejected = llm.Response{Usage: resp.Usage, Timing: resp.Timing}
		repair = issue
		if repair != nil {
			system += "\nThe proposed " + repair.kind + " was not sent. Correct only its missing or invalid " + repair.field + " on this same image. Return one complete computer call preserving every other argument. If uncertain use finish."
		} else {
			system += "\nNothing was sent to the desktop. Recheck this same source image once. Return exactly one computer call with action=transfer and the exact requested value as text, preserving leading zeros. If uncertain use finish with a short reason."
		}
	}
}

// Some providers serialize a finish envelope as plain text and sometimes
// append a note. Unwrap only this exact terminal form. Never promote text
// to a tool call, interpret arbitrary JSON, or skip command validation.
func desktopFinishText(text string) string {
	trim := strings.TrimSpace(text)
	if !strings.HasPrefix(trim, "{") || len(trim) > protocol.MaxBytes {
		return text
	}
	dec := json.NewDecoder(strings.NewReader(trim))
	var envelope json.RawMessage
	if dec.Decode(&envelope) != nil {
		return text
	}
	if _, kind, code := desktopProposal(envelope); kind != "finish" || code != "" {
		return text
	}
	var out struct {
		Text string `json:"text"`
	}
	if json.Unmarshal(envelope, &out) != nil || strings.TrimSpace(out.Text) == "" {
		return text
	}
	suffix := trim[dec.InputOffset():]
	if suffix != "" {
		if !strings.HasPrefix(strings.TrimLeft(suffix, " \t"), "\n") && !strings.HasPrefix(suffix, "\r\n") {
			return text
		}
		suffix = strings.TrimSpace(suffix)
		if strings.HasPrefix(suffix, "{") || strings.HasPrefix(suffix, "[") {
			return text
		}
		out.Text += "\n\n" + suffix
	}
	return out.Text
}

// Binding and validation precede every tool call, even a repaired one.
// A proposal that fails here never becomes a transcript entry or a receipt.
func prepareComputerDecision(driver tools.ComputerController, st tools.ComputerState, resp llm.Response, structured, readback bool) (llm.Response, string, *desktopRepair) {
	calls := resp.Message.ToolCalls()
	var outcome string
	if readback && len(calls) != 0 {
		return llm.Response{}, "scope", nil
	}
	// Plain final text can only terminate the controller.
	if len(calls) == 0 && resp.StopReason == llm.StopEndTurn && (len(st.Actions) == 1 && st.Actions[0] == "finish" || st.Realtime && slices.Contains(st.Actions, "finish")) {
		text := resp.Message.Text()
		if st.OneClick() {
			text, outcome = clickAnswer(text)
		} else if st.Realtime && st.FullDesktop && !structured {
			text = desktopFinishText(text)
		}
		raw, _ := json.Marshal(tools.ComputerRequest{Action: "finish", Text: text})
		calls = []llm.Block{{Name: tools.ComputerName, Input: raw}}
	} else if resp.StopReason != llm.StopToolUse || len(calls) != 1 || calls[0].Name != tools.ComputerName || calls[0].ID == "" || calls[0].InputInvalid {
		return llm.Response{}, "call_shape", nil
	}
	call := calls[0]
	if st.OneClick() && outcome == "" {
		if text, value, ok := clickFinish(call.Input); ok {
			outcome = value
			call.Input, _ = json.Marshal(tools.ComputerRequest{Action: "finish", Text: text})
		}
	}
	var normalized bool
	switch {
	case structured:
		var code string
		call.Input, normalized, code = tools.PrepareLiteralDecision(call.Input, st)
		if code != "" {
			return llm.Response{}, code, nil
		}
	case st.FullDesktop:
		call.Input, normalized = tools.CanonicalDesktopProposal(call.Input, st)
		if text := desktopReadBlocker(st, call.Input); text != "" {
			resp.StopReason = llm.StopEndTurn
			resp.Message = llm.Message{Role: llm.RoleAssistant, Content: []llm.Block{{Type: llm.BlockText, Text: text}}}
			return resp, "", nil
		}
	default:
		call.Input, normalized = tools.CanonicalComputerKey(call.Input, st)
	}
	expanded, err := tools.ExpandComputerDecision(call.Input, st)
	var in tools.ComputerRequest
	code := "binding"
	if err == nil {
		in, err = tools.ValidateComputerCommand(expanded, st)
		code = "validation"
	}
	if err != nil {
		if st.FullDesktop && st.Realtime && st.View != nil {
			reason, issue := desktopIssue(call.Input, st, code)
			return llm.Response{}, reason, issue
		}
		return llm.Response{}, code, nil
	}
	if guard, ok := driver.(interface {
		RepeatsDesktopCommand(tools.ComputerState, tools.ComputerRequest) bool
	}); ok && st.FullDesktop && guard.RepeatsDesktopCommand(st, in) {
		return llm.Response{}, "repeated_operation", nil
	}
	if normalized {
		computerDiagnostic(driver, "normalized")
	}
	if in.Action == "finish" {
		if st.InventoryScope != "" {
			check, ok := driver.(interface {
				VerifyViewInventory(tools.ComputerState, string) (string, string)
			})
			if !ok {
				return llm.Response{}, "scope", nil
			}
			in.Text, outcome = check.VerifyViewInventory(st, outcome)
		} else {
			in.Text = CheckDesktopStatusClaim(in.Text, foregroundItems(st))
		}
		if sink, ok := driver.(interface {
			ComputerClickOutcome(tools.ComputerState, string)
		}); ok && st.OneClick() {
			sink.ComputerClickOutcome(st, outcome)
		}
		resp.StopReason = llm.StopEndTurn
		resp.Message = llm.Message{Role: llm.RoleAssistant, Content: []llm.Block{{Type: llm.BlockText, Text: strings.TrimSpace(in.Text)}}}
	} else {
		call.Input = expanded
		call.ID = "cu_" + protocol.NewID()
		resp.Message = llm.Message{Role: llm.RoleAssistant, Content: []llm.Block{call}}
	}
	return resp, "", nil
}

func correctableValue(s string) bool {
	return s == "missing_value" || s == "value_type" || s == "value_format"
}
