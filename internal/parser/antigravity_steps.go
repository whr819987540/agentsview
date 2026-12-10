package parser

import (
	"encoding/json/v2"
	"fmt"
	"strings"
	"time"
)

// These step types, status codes, and field numbers come from the
// FileDescriptorProto records embedded in the official Antigravity CLI Go
// binary (exa.cortex_pb and exa.codeium_common_pb). Decoding structured Step
// submessages directly preserves reasoning, tool calls, tool results, and
// system/error events without scraping internal custom_extensions or Any type
// URLs, while falling back to the legacy string heuristics when a payload does
// not carry the expected submessage.
const (
	antigravityStepKindCodeAction       antigravityStepKind = 5
	antigravityStepKindGrepSearch       antigravityStepKind = 7
	antigravityStepKindViewFile         antigravityStepKind = 8
	antigravityStepKindListDirectory    antigravityStepKind = 9
	antigravityStepKindRunCommand       antigravityStepKind = 21
	antigravityStepKindCheckpoint       antigravityStepKind = 23
	antigravityStepKindEphemeralMessage antigravityStepKind = 90
	antigravityStepKindSystemMessage    antigravityStepKind = 101
	antigravityStepKindGeneric          antigravityStepKind = 132

	antigravityStepStatusError antigravityStepStatus = 7

	// CortexStepSource values on CortexStepMetadata.source.
	agCortexStepSourceSystem    = 5
	agCortexStepSourceSystemSDK = 6

	// Step (exa.cortex_pb.CortexStep) top-level submessage fields.
	agCortexStepMetadataField         = 5
	agCortexStepCodeActionField       = 10
	agCortexStepGrepSearchField       = 13
	agCortexStepViewFileField         = 14
	agCortexStepListDirectoryField    = 15
	agCortexStepPlannerResponseField  = 20
	agCortexStepErrorMessageField     = 24
	agCortexStepRunCommandField       = 28
	agCortexStepCheckpointField       = 30
	agCortexStepErrorField            = 31
	agCortexStepEphemeralMessageField = 103
	agCortexStepSystemMessageField    = 114
	agCortexStepGenericField          = 140

	// CortexStepMetadata fields.
	agCortexStepMetadataCreatedAtField        = 1
	agCortexStepMetadataSourceField           = 3
	agCortexStepMetadataToolCallField         = 4
	agCortexStepMetadataExecutionIDField      = 12
	agCortexStepMetadataModifiedToolCallField = 29

	// ChatToolCall (exa.codeium_common_pb.ChatToolCall) fields.
	agChatToolCallIDField            = 1
	agChatToolCallNameField          = 2
	agChatToolCallArgumentsJSONField = 3

	// CortexStepPlannerResponse fields.
	agPlannerResponseTextField             = 1
	agPlannerResponseThinkingField         = 3
	agPlannerResponseToolCallsField        = 7
	agPlannerResponseModifiedResponseField = 8
	agPlannerResponseStopReasonField       = 12
	agPlannerResponseRawThinkingField      = 16

	// CortexStepGeneric & GenericStepResult fields.
	agGenericStepResultField     = 2
	agGenericStepResultTextField = 1

	// CortexStepViewFile fields.
	agViewFileContentField    = 4
	agViewFileRawContentField = 9

	// CortexStepRunCommand & CortexStepRunCommandOutput fields.
	agRunCommandStdoutField         = 4
	agRunCommandStderrField         = 5
	agRunCommandCombinedOutputField = 21
	agRunCommandOutputFullField     = 1

	// CortexStepCodeAction, CodeActionResult, DiffBlock, and UnifiedDiff fields.
	agCodeActionResultField      = 2
	agCodeActionDescriptionField = 26
	agCodeActionResultEditField  = 1
	agCodeActionEditDiffField    = 2
	agDiffBlockUnifiedDiffField  = 1
	agUnifiedDiffLinesField      = 3
	agUnifiedDiffLineTextField   = 1
	agUnifiedDiffLineTypeField   = 2
	agUnifiedDiffLineTypeInsert  = 1
	agUnifiedDiffLineTypeDelete  = 2

	// CortexStepGrepSearch fields.
	agGrepSearchQueryField         = 1
	agGrepSearchRawOutputField     = 3
	agGrepSearchSearchPathURIField = 11

	// CortexStepListDirectory fields.
	agListDirectoryPathURIField = 1

	// CortexStepCheckpoint fields.
	agCheckpointSessionSummaryField = 5
	agCheckpointUserRequestsField   = 19

	// CortexStepEphemeralMessage fields.
	agEphemeralMessageContentField             = 1
	agEphemeralMessageTriggeredHeuristicsField = 3

	// CortexStepSystemMessage fields.
	agSystemMessageTextField      = 1
	agSystemMessageEventTypeField = 3

	// CortexStepErrorMessage & CortexErrorDetails fields.
	agErrorMessageErrorField      = 3
	agErrorDetailsUserErrorField  = 1
	agErrorDetailsShortErrorField = 2
	agErrorDetailsFullErrorField  = 3
	agErrorDetailsModelErrorField = 9

	agSideQuestionBoundaryEvent = "side_question_boundary"
)

type antigravityDecodedStepMeta struct {
	createdAt        time.Time
	source           uint64
	executionID      string
	toolCall         antigravityDecodedToolCall
	modifiedToolCall antigravityDecodedToolCall
}

type antigravityDecodedToolCall struct {
	id            string
	name          string
	argumentsJSON string
}

func (m antigravityDecodedStepMeta) toolUseID() string {
	if m.modifiedToolCall.id != "" {
		return m.modifiedToolCall.id
	}
	if m.toolCall.id != "" {
		return m.toolCall.id
	}
	return m.executionID
}

func (m antigravityDecodedStepMeta) hasToolCall() bool {
	return m.modifiedToolCall.id != "" || m.modifiedToolCall.name != "" ||
		m.toolCall.id != "" || m.toolCall.name != ""
}

func agProtoSanitizedString(f agProtoField) (string, bool) {
	s, ok := agProtoString(f)
	if !ok {
		return "", false
	}
	return strings.ReplaceAll(s, "\x00", "\uFFFD"), true
}

func agProtoFindSanitizedString(fields []agProtoField, num int) (string, bool) {
	f, ok := agProtoFind(fields, num)
	if !ok {
		return "", false
	}
	return agProtoSanitizedString(f)
}

func agProtoSubmessage(fields []agProtoField, num int) ([]agProtoField, bool) {
	f, ok := agProtoFind(fields, num)
	if !ok || f.Wire != pbWireBytes {
		return nil, false
	}
	if len(f.Bytes) == 0 {
		return nil, true
	}
	if f.Nested != nil {
		return f.Nested, true
	}
	return nil, false
}

func isPlausibleAntigravityEpochSeconds(sec int64) bool {
	return sec > 946_684_800 && sec < 4_102_444_800
}

func antigravityStepMetadataTimestamp(fields []agProtoField) time.Time {
	return extractAntigravityStepMetadata(fields).createdAt
}

func extractAntigravityStepMetadata(fields []agProtoField) antigravityDecodedStepMeta {
	metaFields, ok := agProtoSubmessage(fields, agCortexStepMetadataField)
	if !ok || len(metaFields) == 0 {
		return antigravityDecodedStepMeta{}
	}
	var out antigravityDecodedStepMeta
	if tsFields, ok := agProtoSubmessage(metaFields, agCortexStepMetadataCreatedAtField); ok && len(tsFields) > 0 {
		if sec, nanos, ok := agProtoTimestamp(tsFields); ok && isPlausibleAntigravityEpochSeconds(sec) {
			out.createdAt = time.Unix(sec, int64(nanos))
		}
	}
	if srcField, ok := agProtoFind(metaFields, agCortexStepMetadataSourceField); ok && srcField.Wire == pbWireVarint {
		out.source = srcField.Varint
	}
	if execID, ok := agProtoFindSanitizedString(metaFields, agCortexStepMetadataExecutionIDField); ok {
		out.executionID = strings.TrimSpace(execID)
	}
	if tcFields, ok := agProtoSubmessage(metaFields, agCortexStepMetadataToolCallField); ok && len(tcFields) > 0 {
		out.toolCall, _ = decodeAntigravityChatToolCall(tcFields)
	}
	if mtcFields, ok := agProtoSubmessage(metaFields, agCortexStepMetadataModifiedToolCallField); ok && len(mtcFields) > 0 {
		out.modifiedToolCall, _ = decodeAntigravityChatToolCall(mtcFields)
	}
	return out
}

func decodeAntigravityChatToolCall(fields []agProtoField) (antigravityDecodedToolCall, bool) {
	var tc antigravityDecodedToolCall
	if id, ok := agProtoFindSanitizedString(fields, agChatToolCallIDField); ok {
		tc.id = strings.TrimSpace(id)
	}
	if name, ok := agProtoFindSanitizedString(fields, agChatToolCallNameField); ok {
		tc.name = strings.TrimSpace(name)
	}
	if args, ok := agProtoFindSanitizedString(fields, agChatToolCallArgumentsJSONField); ok {
		tc.argumentsJSON = normalizeAntigravityBrainToolArgs(args)
	}
	return tc, tc.name != "" || tc.id != ""
}

func looksLikeAntigravityPlannerResponse(fields []agProtoField) bool {
	if len(fields) == 0 {
		return true
	}
	for _, f := range fields {
		switch f.Number {
		case agPlannerResponseTextField,
			agPlannerResponseThinkingField,
			agPlannerResponseModifiedResponseField,
			agPlannerResponseRawThinkingField:
			if f.Wire == pbWireBytes {
				if _, ok := agProtoString(f); ok {
					return true
				}
			}
		case agPlannerResponseToolCallsField:
			if f.Wire == pbWireBytes && f.Nested != nil {
				if tc, ok := decodeAntigravityChatToolCall(f.Nested); ok && tc.name != "" {
					return true
				}
			}
		case agPlannerResponseStopReasonField:
			if f.Wire == pbWireVarint {
				return true
			}
		}
	}
	return false
}

func decodeAntigravityStructuredStep(
	step antigravityStep,
	stepStatus antigravityStepStatus,
) (
	msg ParsedMessage,
	decoded bool,
	exactPrompt bool,
	structured bool,
	sideQuestionBoundary bool,
) {
	meta := extractAntigravityStepMetadata(step.fields)

	switch step.kind {
	case antigravityStepKindUserInput:
		role := RoleUser
		isSystem := false
		if meta.source == agCortexStepSourceSystem || meta.source == agCortexStepSourceSystemSDK {
			role = RoleSystem
			isSystem = true
		}
		if prompt, ok := antigravityUserResponse(step.fields); ok {
			return ParsedMessage{
				Role:          role,
				IsSystem:      isSystem,
				Content:       prompt,
				ContentLength: len(prompt),
				Timestamp:     step.timestamp,
				SourceType:    "USER_INPUT",
			}, true, !isSystem, true, false
		}
		if typedPrompt := antigravityUserInputText(step.fields); typedPrompt != "" {
			return ParsedMessage{
				Role:                   role,
				IsSystem:               isSystem,
				Content:                typedPrompt,
				ContentLength:          len(typedPrompt),
				Timestamp:              step.timestamp,
				SourceType:             "USER_INPUT",
				antigravityTypedPrompt: !isSystem,
			}, true, false, true, false
		}
		return ParsedMessage{}, false, false, false, false

	case antigravityStepKindPlannerResponse:
		prFields, ok := agProtoSubmessage(step.fields, agCortexStepPlannerResponseField)
		if !ok || !looksLikeAntigravityPlannerResponse(prFields) {
			return ParsedMessage{}, false, false, false, false
		}
		return decodeAntigravityPlannerResponseStep(step, prFields)

	case antigravityStepKindGeneric:
		genFields, hasGen := agProtoSubmessage(step.fields, agCortexStepGenericField)
		_, hasErr := agProtoSubmessage(step.fields, agCortexStepErrorField)
		if !hasGen && !hasErr && !meta.hasToolCall() {
			return ParsedMessage{}, false, false, false, false
		}
		tuid := meta.toolUseID()
		if tuid == "" {
			if stepStatus.inProgress() {
				return ParsedMessage{}, false, false, true, false
			}
			return ParsedMessage{}, false, false, false, false
		}
		var resultText string
		if hasGen {
			if resFields, ok := agProtoSubmessage(genFields, agGenericStepResultField); ok {
				if text, ok := agProtoFindSanitizedString(resFields, agGenericStepResultTextField); ok {
					resultText = stripAntigravityBrainToolResultTimestamps(text)
				}
			}
		}
		if resultText == "" {
			resultText = formatAntigravityStepError(step.fields)
		}
		return buildAntigravityToolResultCarrier(
			tuid, "GENERIC", resultText, step.timestamp, stepStatus,
		)

	case antigravityStepKindViewFile:
		vfFields, ok := agProtoSubmessage(step.fields, agCortexStepViewFileField)
		tuid := meta.toolUseID()
		if !ok || tuid == "" {
			return ParsedMessage{}, false, false, false, false
		}
		resultText, _ := agProtoFindSanitizedString(vfFields, agViewFileContentField)
		if resultText == "" {
			resultText, _ = agProtoFindSanitizedString(vfFields, agViewFileRawContentField)
		}
		if resultText == "" {
			resultText = formatAntigravityStepError(step.fields)
		}
		return buildAntigravityToolResultCarrier(
			tuid, "VIEW_FILE", resultText, step.timestamp, stepStatus,
		)

	case antigravityStepKindRunCommand:
		rcFields, ok := agProtoSubmessage(step.fields, agCortexStepRunCommandField)
		tuid := meta.toolUseID()
		if !ok || tuid == "" {
			return ParsedMessage{}, false, false, false, false
		}
		resultText := decodeAntigravityRunCommandOutput(rcFields)
		if resultText == "" {
			resultText = formatAntigravityStepError(step.fields)
		}
		return buildAntigravityToolResultCarrier(
			tuid, "RUN_COMMAND", resultText, step.timestamp, stepStatus,
		)

	case antigravityStepKindCodeAction:
		caFields, ok := agProtoSubmessage(step.fields, agCortexStepCodeActionField)
		tuid := meta.toolUseID()
		if !ok || tuid == "" {
			return ParsedMessage{}, false, false, false, false
		}
		resultText := decodeAntigravityCodeActionOutput(caFields)
		if resultText == "" {
			resultText = formatAntigravityStepError(step.fields)
		}
		return buildAntigravityToolResultCarrier(
			tuid, "CODE_ACTION", resultText, step.timestamp, stepStatus,
		)

	case antigravityStepKindGrepSearch:
		gsFields, ok := agProtoSubmessage(step.fields, agCortexStepGrepSearchField)
		tuid := meta.toolUseID()
		if !ok || tuid == "" {
			return ParsedMessage{}, false, false, false, false
		}
		resultText, _ := agProtoFindSanitizedString(gsFields, agGrepSearchRawOutputField)
		if resultText == "" {
			query, _ := agProtoFindSanitizedString(gsFields, agGrepSearchQueryField)
			uri, _ := agProtoFindSanitizedString(gsFields, agGrepSearchSearchPathURIField)
			if query != "" || uri != "" {
				resultText = fmt.Sprintf("Search for query %q in path %s", query, uri)
			}
		}
		if resultText == "" {
			resultText = formatAntigravityStepError(step.fields)
		}
		return buildAntigravityToolResultCarrier(
			tuid, "GREP_SEARCH", resultText, step.timestamp, stepStatus,
		)

	case antigravityStepKindListDirectory:
		ldFields, ok := agProtoSubmessage(step.fields, agCortexStepListDirectoryField)
		tuid := meta.toolUseID()
		if !ok || tuid == "" {
			return ParsedMessage{}, false, false, false, false
		}
		var resultText string
		if uri, ok := agProtoFindSanitizedString(ldFields, agListDirectoryPathURIField); ok && uri != "" {
			resultText = "List directory: " + uri
		}
		if resultText == "" {
			resultText = formatAntigravityStepError(step.fields)
		}
		return buildAntigravityToolResultCarrier(
			tuid, "LIST_DIRECTORY", resultText, step.timestamp, stepStatus,
		)

	case antigravityStepKindSystemMessage:
		smFields, ok := agProtoSubmessage(step.fields, agCortexStepSystemMessageField)
		if !ok {
			return ParsedMessage{}, false, false, false, false
		}
		text, _ := agProtoFindSanitizedString(smFields, agSystemMessageTextField)
		eventType, _ := agProtoFindSanitizedString(smFields, agSystemMessageEventTypeField)
		boundary := strings.TrimSpace(eventType) == agSideQuestionBoundaryEvent
		if strings.TrimSpace(text) == "" {
			return ParsedMessage{}, false, false, true, boundary
		}
		return ParsedMessage{
			Role:          RoleSystem,
			IsSystem:      true,
			Content:       text,
			ContentLength: len(text),
			Timestamp:     step.timestamp,
			SourceType:    "SYSTEM_MESSAGE",
		}, true, false, true, boundary

	case antigravityStepKindEphemeralMessage:
		emFields, ok := agProtoSubmessage(step.fields, agCortexStepEphemeralMessageField)
		if !ok {
			return ParsedMessage{}, false, false, false, false
		}
		text, _ := agProtoFindSanitizedString(emFields, agEphemeralMessageContentField)
		boundary := false
		for _, f := range emFields {
			if f.Number == agEphemeralMessageTriggeredHeuristicsField {
				if h, ok := agProtoSanitizedString(f); ok && strings.TrimSpace(h) == agSideQuestionBoundaryEvent {
					boundary = true
				}
			}
		}
		if strings.TrimSpace(text) == "" {
			return ParsedMessage{}, false, false, true, boundary
		}
		return ParsedMessage{
			Role:          RoleSystem,
			IsSystem:      true,
			Content:       text,
			ContentLength: len(text),
			Timestamp:     step.timestamp,
			SourceType:    "EPHEMERAL_MESSAGE",
		}, true, false, true, boundary

	case antigravityStepKindCheckpoint:
		cpFields, ok := agProtoSubmessage(step.fields, agCortexStepCheckpointField)
		if !ok {
			return ParsedMessage{}, false, false, false, false
		}
		var requests []string
		for _, f := range cpFields {
			if f.Number == agCheckpointUserRequestsField {
				if req, ok := agProtoSanitizedString(f); ok && strings.TrimSpace(req) != "" {
					requests = append(requests, req)
				}
			}
		}
		summary, _ := agProtoFindSanitizedString(cpFields, agCheckpointSessionSummaryField)
		var parts []string
		if len(requests) > 0 {
			parts = append(parts, "User Requests: "+strings.Join(requests, ", "))
		}
		if strings.TrimSpace(summary) != "" {
			parts = append(parts, summary)
		}
		if len(parts) == 0 {
			return ParsedMessage{}, false, false, true, false
		}
		content := "[Checkpoint]\n" + strings.Join(parts, "\n")
		return ParsedMessage{
			Role:          RoleSystem,
			IsSystem:      true,
			Content:       content,
			ContentLength: len(content),
			Timestamp:     step.timestamp,
			SourceType:    "CHECKPOINT",
		}, true, false, true, false

	case antigravityStepKindErrorMessage:
		emFields, ok := agProtoSubmessage(step.fields, agCortexStepErrorMessageField)
		if !ok || len(emFields) == 0 {
			return ParsedMessage{}, false, false, false, false
		}
		errFields, ok := agProtoSubmessage(emFields, agErrorMessageErrorField)
		if !ok {
			return ParsedMessage{}, false, false, false, false
		}
		content := formatAntigravityErrorDetails(errFields)
		if strings.TrimSpace(content) == "" {
			return ParsedMessage{}, false, false, true, false
		}
		return ParsedMessage{
			Role:          RoleSystem,
			IsSystem:      true,
			Content:       content,
			ContentLength: len(content),
			Timestamp:     step.timestamp,
			SourceType:    "ERROR_MESSAGE",
		}, true, false, true, false
	}

	return ParsedMessage{}, false, false, false, false
}

func decodeAntigravityPlannerResponseStep(
	step antigravityStep,
	prFields []agProtoField,
) (ParsedMessage, bool, bool, bool, bool) {
	response, _ := agProtoFindSanitizedString(prFields, agPlannerResponseModifiedResponseField)
	if response == "" {
		response, _ = agProtoFindSanitizedString(prFields, agPlannerResponseTextField)
	}
	thinking, _ := agProtoFindSanitizedString(prFields, agPlannerResponseThinkingField)
	if thinking == "" {
		thinking, _ = agProtoFindSanitizedString(prFields, agPlannerResponseRawThinkingField)
	}

	var toolCalls []ParsedToolCall
	var toolHeaders []string
	for _, f := range prFields {
		if f.Number != agPlannerResponseToolCallsField || f.Wire != pbWireBytes || f.Nested == nil {
			continue
		}
		tc, ok := decodeAntigravityChatToolCall(f.Nested)
		if !ok || tc.name == "" {
			continue
		}
		cat := NormalizeToolCategory(tc.name)
		header := formatToolHeader(cat, agyToolDetail(tc.name, tc.argumentsJSON))
		toolHeaders = append(toolHeaders, header)
		toolCalls = append(toolCalls, ParsedToolCall{
			ToolUseID: tc.id,
			ToolName:  tc.name,
			Category:  cat,
			InputJSON: tc.argumentsJSON,
		})
	}

	content := response
	if content == "" && len(toolHeaders) > 0 {
		content = strings.Join(toolHeaders, "\n")
		for i := range toolCalls {
			toolCalls[i].Rendering = toolHeaders[i]
		}
	}

	if strings.TrimSpace(content) == "" && strings.TrimSpace(thinking) == "" && len(toolCalls) == 0 {
		return ParsedMessage{}, false, false, true, false
	}

	return ParsedMessage{
		Role:          RoleAssistant,
		Content:       content,
		ContentLength: len(content),
		ThinkingText:  thinking,
		HasThinking:   thinking != "",
		ToolCalls:     toolCalls,
		HasToolUse:    len(toolCalls) > 0,
		Timestamp:     step.timestamp,
		SourceType:    "PLANNER_RESPONSE",
	}, true, false, true, false
}

func buildAntigravityToolResultCarrier(
	toolUseID, sourceType, resultText string,
	ts time.Time,
	stepStatus antigravityStepStatus,
) (ParsedMessage, bool, bool, bool, bool) {
	if resultText == "" && stepStatus != antigravityStepStatusError && stepStatus.inProgress() {
		return ParsedMessage{}, false, false, true, false
	}
	resStatus := ""
	if stepStatus == antigravityStepStatusError {
		resStatus = "errored"
	}
	resJSON, _ := json.Marshal(resultText)
	return ParsedMessage{
		Role:      RoleUser,
		Content:   "",
		Timestamp: ts,
		ToolResults: []ParsedToolResult{{
			ToolUseID:     toolUseID,
			Source:        "tool_result",
			Status:        resStatus,
			ContentRaw:    string(resJSON),
			ContentLength: len(resultText),
		}},
		SourceType: sourceType,
	}, true, false, true, false
}

func decodeAntigravityRunCommandOutput(rcFields []agProtoField) string {
	if combField, ok := agProtoFind(rcFields, agRunCommandCombinedOutputField); ok && combField.Wire == pbWireBytes {
		if combField.Nested != nil {
			if full, ok := agProtoFindSanitizedString(combField.Nested, agRunCommandOutputFullField); ok && full != "" {
				return full
			}
		} else if full, ok := agProtoSanitizedString(combField); ok && full != "" {
			return full
		}
	}
	stdout, _ := agProtoFindSanitizedString(rcFields, agRunCommandStdoutField)
	stderr, _ := agProtoFindSanitizedString(rcFields, agRunCommandStderrField)
	switch {
	case stdout != "" && stderr != "":
		return stdout + "\n" + stderr
	case stdout != "":
		return stdout
	default:
		return stderr
	}
}

func decodeAntigravityCodeActionOutput(caFields []agProtoField) string {
	if resFields, ok := agProtoSubmessage(caFields, agCodeActionResultField); ok && len(resFields) > 0 {
		if diff := formatAntigravityCodeActionDiff(resFields); diff != "" {
			return diff
		}
	}
	desc, _ := agProtoFindSanitizedString(caFields, agCodeActionDescriptionField)
	return desc
}

func formatAntigravityCodeActionDiff(resFields []agProtoField) string {
	editFields, ok := agProtoSubmessage(resFields, agCodeActionResultEditField)
	if !ok {
		return ""
	}
	diffFields, ok := agProtoSubmessage(editFields, agCodeActionEditDiffField)
	if !ok {
		return ""
	}
	udFields, ok := agProtoSubmessage(diffFields, agDiffBlockUnifiedDiffField)
	if !ok {
		return ""
	}
	var sb strings.Builder
	wrote := false
	for _, f := range udFields {
		if f.Number != agUnifiedDiffLinesField || f.Wire != pbWireBytes || f.Nested == nil {
			continue
		}
		if !wrote {
			sb.WriteString("```diff\n")
			wrote = true
		}
		text, _ := agProtoFindSanitizedString(f.Nested, agUnifiedDiffLineTextField)
		lineType := uint64(0)
		if tf, ok := agProtoFind(f.Nested, agUnifiedDiffLineTypeField); ok && tf.Wire == pbWireVarint {
			lineType = tf.Varint
		}
		switch lineType {
		case agUnifiedDiffLineTypeInsert:
			sb.WriteString("+" + text + "\n")
		case agUnifiedDiffLineTypeDelete:
			sb.WriteString("-" + text + "\n")
		default:
			sb.WriteString(" " + text + "\n")
		}
	}
	if !wrote {
		return ""
	}
	sb.WriteString("```")
	return sb.String()
}

func formatAntigravityStepError(stepFields []agProtoField) string {
	errFields, ok := agProtoSubmessage(stepFields, agCortexStepErrorField)
	if !ok || len(errFields) == 0 {
		return ""
	}
	return formatAntigravityErrorDetails(errFields)
}

// formatAntigravityErrorDetails formats user- and model-facing messages from a
// CortexErrorDetails submessage while deduplicating repeated texts and
// omitting internal HTTP trace headers (full_error) when summary fields exist.
func formatAntigravityErrorDetails(errFields []agProtoField) string {
	var parts []string
	appendUnique := func(s string) {
		trimmed := strings.TrimSpace(s)
		if trimmed == "" {
			return
		}
		for _, existing := range parts {
			if strings.TrimSpace(existing) == trimmed {
				return
			}
		}
		parts = append(parts, trimmed)
	}
	for _, num := range []int{
		agErrorDetailsUserErrorField,
		agErrorDetailsShortErrorField,
		agErrorDetailsModelErrorField,
	} {
		if s, ok := agProtoFindSanitizedString(errFields, num); ok {
			appendUnique(s)
		}
	}
	if len(parts) == 0 {
		if full, ok := agProtoFindSanitizedString(errFields, agErrorDetailsFullErrorField); ok {
			appendUnique(full)
		}
	}
	return strings.Join(parts, "\n\n")
}

// hasFullStructuredCoverage reports whether every step the conversation owns
// decoded via structured CortexStep protobuf fields with a step timestamp (or
// is a structured non-emitting step such as an in-progress placeholder).
// Heuristic loose-string fallbacks and untimed synthetic payloads return false
// so they stay in summary mode.
func (r *antigravityStepLoadResult) hasFullStructuredCoverage(
	fork antigravityCLIFork,
) bool {
	if len(r.steps) == 0 {
		return false
	}
	check := func(skipInherited bool) (int, bool) {
		count := 0
		for _, step := range r.steps {
			if skipInherited && fork.inherited(step.idx) {
				continue
			}
			count++
			if !step.structured {
				return count, false
			}
			if step.decoded && step.msg.Timestamp.IsZero() {
				return count, false
			}
		}
		return count, count > 0
	}
	if count, ok := check(true); count > 0 {
		return ok
	}
	_, ok := check(false)
	return ok
}
