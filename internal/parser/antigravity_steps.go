package parser

import (
	"encoding/json/v2"
	"fmt"
	"slices"
	"strings"
	"time"
)

// A step payload is a gemini_coder.Step (exa.cortex_pb.CortexStep in older
// builds). Its type, status, and metadata sit beside a oneof that holds the
// body for that step type. These step types, status codes, and field numbers
// come from the FileDescriptorProto records embedded in the official
// Antigravity CLI Go binary. Reading each body by field number preserves
// reasoning, tool calls, tool results, and system/error events without
// scraping internal custom_extensions or Any type URLs. A step whose body
// this decoder does not read produces no message rather than text guessed
// from the payload.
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

	// Step top-level fields: its type and status, then the submessages.
	agCortexStepTypeField             = 1
	agCortexStepStatusField           = 4
	agCortexStepMetadataField         = 5
	agCortexStepCodeActionField       = 10
	agCortexStepGrepSearchField       = 13
	agCortexStepViewFileField         = 14
	agCortexStepListDirectoryField    = 15
	agCortexStepUserInputField        = 19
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

	// CortexStepUserInput: user_response is the prompt exactly as the
	// conversation recorded it, and items the TextOrScopeItem entries it was
	// typed as.
	agCortexStepUserInputUserResponseField = 2
	agCortexStepUserInputItemsField        = 3
	agTextOrScopeItemTextField             = 1
	agTextOrScopeItemItemField             = 2

	// ContextScopeItem.slash_command -> SlashCommandScopeItem.info ->
	// SlashCommandInfo.name.
	agContextScopeItemSlashCommandField = 27
	agSlashCommandScopeItemInfoField    = 1
	agSlashCommandInfoNameField         = 1

	// CortexStepPlannerResponse fields.
	agPlannerResponseTextField             = 1
	agPlannerResponseThinkingField         = 3
	agPlannerResponseToolCallsField        = 7
	agPlannerResponseModifiedResponseField = 8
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

	// CortexStepCheckpoint fields. Older builds list the requests as plain
	// strings in user_requests; newer ones as CapturedUserRequest messages in
	// captured_user_requests.
	agCheckpointSessionSummaryField       = 5
	agCheckpointUserRequestsField         = 19
	agCheckpointCapturedUserRequestsField = 30
	agCapturedUserRequestTextField        = 1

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

// antigravityDecodedStep is what one step's payload decodes to.
type antigravityDecodedStep struct {
	msg ParsedMessage
	// decoded reports that msg has something to show.
	decoded bool
	// structured reports that the decoder read what the step holds for the
	// transcript: its typed body, or nothing yet while the step is running.
	// It stays false for a step whose body is unknown or was cleared.
	structured bool
	// exactPrompt reports that msg is a prompt read from user_input, which
	// history.jsonl must not overwrite.
	exactPrompt bool
	// outputMissing reports that a finished tool step holds neither output
	// nor error, so its result is empty or a stand-in built from the call.
	outputMissing        bool
	sideQuestionBoundary bool
	// ranCall is the call a tool step ran, from its metadata.
	ranCall ParsedToolCall
}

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

// parsed renders the call as the transcript stores it.
func (c antigravityDecodedToolCall) parsed() ParsedToolCall {
	return ParsedToolCall{
		ToolUseID: c.id,
		ToolName:  c.name,
		Category:  NormalizeToolCategory(c.name),
		InputJSON: c.argumentsJSON,
	}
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

// ranCall returns the call the step ran as its planner step made it, under the
// ID the step's result carries, or the zero call when the step names none.
func (m antigravityDecodedStepMeta) ranCall() ParsedToolCall {
	if !m.hasToolCall() {
		return ParsedToolCall{}
	}
	call := m.toolCall
	if call.name == "" {
		call = m.modifiedToolCall
	}
	call.id = m.toolUseID()
	return call.parsed()
}

// agProtoSanitizedString returns f as a UTF-8 string with NUL runes replaced,
// as in agProtoCollectStrings, so stored text stays valid for PostgreSQL.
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

// isPlausibleAntigravityEpochSeconds bounds a step time to the years 2000 to
// 2100, which a malformed payload can fall outside of.
func isPlausibleAntigravityEpochSeconds(sec int64) bool {
	return sec > 946_684_800 && sec < 4_102_444_800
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
		tc.argumentsJSON = args
	}
	return tc, tc.name != "" || tc.id != ""
}

// decodeAntigravityStructuredStep renders a step by its typed body:
//   - user_input: a user message with the prompt, or a system row when the
//     producer wrote it.
//   - planner_response: an assistant message with the reply, thinking, and
//     tool calls.
//   - a tool step: a result-only user message the sync engine pairs with the
//     call the step names, as for the trajectory sidecar.
//   - system_message, ephemeral_message, checkpoint (a compaction summary),
//     and error_message: a system row.
func decodeAntigravityStructuredStep(
	step antigravityStep,
	stepStatus antigravityStepStatus,
) antigravityDecodedStep {
	meta := extractAntigravityStepMetadata(step.fields)
	switch step.kind {
	case antigravityStepKindUserInput:
		return decodeAntigravityUserInputStep(step, meta, stepStatus)
	case antigravityStepKindPlannerResponse:
		planner, ok := agProtoSubmessage(step.fields, agCortexStepPlannerResponseField)
		if !ok {
			return antigravityDecodedStep{structured: stepStatus.inProgress()}
		}
		return decodeAntigravityPlannerResponseStep(step, planner)
	case antigravityStepKindSystemMessage,
		antigravityStepKindEphemeralMessage,
		antigravityStepKindCheckpoint,
		antigravityStepKindErrorMessage:
		return decodeAntigravitySystemStep(step, stepStatus)
	default:
		return decodeAntigravityToolStep(step, meta, stepStatus)
	}
}

func decodeAntigravityUserInputStep(
	step antigravityStep,
	meta antigravityDecodedStepMeta,
	stepStatus antigravityStepStatus,
) antigravityDecodedStep {
	input, _ := agProtoSubmessage(step.fields, agCortexStepUserInputField)
	prompt, _ := agProtoFindSanitizedString(input, agCortexStepUserInputUserResponseField)
	if strings.TrimSpace(prompt) == "" {
		prompt = antigravityUserInputText(input)
	}
	if prompt == "" {
		return antigravityDecodedStep{structured: stepStatus.inProgress()}
	}
	msg := ParsedMessage{
		Role:          RoleUser,
		Content:       prompt,
		DialogueText:  antigravityDialogueText(prompt),
		ContentLength: len(prompt),
		Timestamp:     step.timestamp,
		SourceType:    "USER_INPUT",
	}
	if meta.source == agCortexStepSourceSystem || meta.source == agCortexStepSourceSystemSDK {
		msg.Role = RoleSystem
		msg.IsSystem = true
		msg.DialogueText = nil
	}
	return antigravityDecodedStep{
		msg: msg, decoded: true, structured: true, exactPrompt: !msg.IsSystem,
	}
}

// antigravityUserInputText returns the prompt a user_input's items were typed
// as: the first text item, after any slash commands picked before it. Later
// items can contain harness metadata.
func antigravityUserInputText(input []agProtoField) string {
	var prefix strings.Builder
	for _, item := range input {
		if item.Number != agCortexStepUserInputItemsField {
			continue
		}
		if name := antigravitySlashCommandName(item.Nested); name != "" {
			prefix.WriteString("/" + name)
			continue
		}
		text, _ := agProtoFindSanitizedString(item.Nested, agTextOrScopeItemTextField)
		if strings.TrimSpace(text) != "" {
			return strings.TrimSpace(prefix.String() + text)
		}
	}
	return ""
}

// antigravitySlashCommandName returns the slash command a TextOrScopeItem
// names, or "".
func antigravitySlashCommandName(item []agProtoField) string {
	scope, _ := agProtoSubmessage(item, agTextOrScopeItemItemField)
	slash, _ := agProtoSubmessage(scope, agContextScopeItemSlashCommandField)
	info, _ := agProtoSubmessage(slash, agSlashCommandScopeItemInfoField)
	name, _ := agProtoFindSanitizedString(info, agSlashCommandInfoNameField)
	return name
}

// decodeAntigravityPlannerResponseStep renders a model turn. A turn that only
// calls tools shows the call headers as its text, as the trajectory reader
// does.
func decodeAntigravityPlannerResponseStep(
	step antigravityStep,
	prFields []agProtoField,
) antigravityDecodedStep {
	response, _ := agProtoFindSanitizedString(prFields, agPlannerResponseModifiedResponseField)
	if response == "" {
		response, _ = agProtoFindSanitizedString(prFields, agPlannerResponseTextField)
	}
	thinking, _ := agProtoFindSanitizedString(prFields, agPlannerResponseThinkingField)
	if thinking == "" {
		thinking, _ = agProtoFindSanitizedString(prFields, agPlannerResponseRawThinkingField)
	}

	var toolCalls []ParsedToolCall
	for _, f := range prFields {
		if f.Number != agPlannerResponseToolCallsField || f.Wire != pbWireBytes || f.Nested == nil {
			continue
		}
		tc, ok := decodeAntigravityChatToolCall(f.Nested)
		if !ok || tc.name == "" {
			continue
		}
		if tc.id == "" {
			tc.id = fmt.Sprintf("ag-step-%d-%d", step.idx, len(toolCalls))
		}
		toolCalls = append(toolCalls, tc.parsed())
	}

	content := response
	if content == "" && len(toolCalls) > 0 {
		for i := range toolCalls {
			toolCalls[i].Rendering = antigravityToolHeader(toolCalls[i])
		}
		content = antigravityToolHeaders(toolCalls)
	}

	if strings.TrimSpace(content) == "" && strings.TrimSpace(thinking) == "" && len(toolCalls) == 0 {
		return antigravityDecodedStep{structured: true}
	}

	return antigravityDecodedStep{
		msg: ParsedMessage{
			Role:          RoleAssistant,
			Content:       content,
			DialogueText:  antigravityDialogueText(response),
			ContentLength: len(content),
			ThinkingText:  thinking,
			HasThinking:   thinking != "",
			ToolCalls:     toolCalls,
			HasToolUse:    len(toolCalls) > 0,
			Timestamp:     step.timestamp,
			SourceType:    "PLANNER_RESPONSE",
		},
		decoded:    true,
		structured: true,
	}
}

// antigravityToolHeader is the header a call contributes to a turn without
// prose.
func antigravityToolHeader(call ParsedToolCall) string {
	return formatToolHeader(
		call.Category, agyToolDetail(call.ToolName, call.InputJSON),
	)
}

// antigravityToolHeaders joins the call headers a turn without prose shows.
func antigravityToolHeaders(calls []ParsedToolCall) string {
	headers := make([]string, len(calls))
	for i := range calls {
		headers[i] = calls[i].Rendering
	}
	return strings.Join(headers, "\n")
}

// decodeAntigravitySystemStep renders a step the harness wrote. A step whose
// body was cleared leaves structured false, so the brain transcript can supply
// its text.
func decodeAntigravitySystemStep(
	step antigravityStep, stepStatus antigravityStepStatus,
) antigravityDecodedStep {
	var text, sourceType string
	var hasBody, boundary bool
	switch step.kind {
	case antigravityStepKindSystemMessage:
		var body []agProtoField
		body, hasBody = agProtoSubmessage(step.fields, agCortexStepSystemMessageField)
		text, _ = agProtoFindSanitizedString(body, agSystemMessageTextField)
		eventType, _ := agProtoFindSanitizedString(body, agSystemMessageEventTypeField)
		boundary = strings.TrimSpace(eventType) == agSideQuestionBoundaryEvent
		sourceType = "SYSTEM_MESSAGE"
	case antigravityStepKindEphemeralMessage:
		var body []agProtoField
		body, hasBody = agProtoSubmessage(step.fields, agCortexStepEphemeralMessageField)
		text, _ = agProtoFindSanitizedString(body, agEphemeralMessageContentField)
		for _, f := range body {
			if f.Number != agEphemeralMessageTriggeredHeuristicsField {
				continue
			}
			if h, ok := agProtoSanitizedString(f); ok && strings.TrimSpace(h) == agSideQuestionBoundaryEvent {
				boundary = true
			}
		}
		sourceType = "EPHEMERAL_MESSAGE"
	case antigravityStepKindCheckpoint:
		var body []agProtoField
		body, hasBody = agProtoSubmessage(step.fields, agCortexStepCheckpointField)
		text = formatAntigravityCheckpoint(body)
		sourceType = "CHECKPOINT"
	case antigravityStepKindErrorMessage:
		var details []agProtoField
		body, _ := agProtoSubmessage(step.fields, agCortexStepErrorMessageField)
		details, hasBody = agProtoSubmessage(body, agErrorMessageErrorField)
		text = formatAntigravityErrorDetails(details)
		sourceType = "ERROR_MESSAGE"
	default:
		// The caller passes only the kinds above.
	}
	if strings.TrimSpace(text) == "" {
		return antigravityDecodedStep{
			structured:           hasBody || stepStatus.inProgress(),
			sideQuestionBoundary: boundary,
		}
	}
	return antigravityDecodedStep{
		msg: ParsedMessage{
			Role:          RoleSystem,
			IsSystem:      true,
			Content:       text,
			ContentLength: len(text),
			Timestamp:     step.timestamp,
			SourceType:    sourceType,
		},
		decoded:              true,
		structured:           true,
		sideQuestionBoundary: boundary,
	}
}

// formatAntigravityCheckpoint renders the requests and the compaction summary
// a checkpoint recorded.
func formatAntigravityCheckpoint(checkpoint []agProtoField) string {
	var requests []string
	for _, f := range checkpoint {
		var text string
		switch f.Number {
		case agCheckpointUserRequestsField:
			text, _ = agProtoSanitizedString(f)
		case agCheckpointCapturedUserRequestsField:
			text, _ = agProtoFindSanitizedString(f.Nested, agCapturedUserRequestTextField)
		}
		// A build that writes both lists repeats the same requests.
		if strings.TrimSpace(text) != "" && !slices.Contains(requests, text) {
			requests = append(requests, text)
		}
	}
	var parts []string
	if len(requests) > 0 {
		parts = append(parts, "User Requests: "+strings.Join(requests, ", "))
	}
	if summary, _ := agProtoFindSanitizedString(
		checkpoint, agCheckpointSessionSummaryField,
	); strings.TrimSpace(summary) != "" {
		parts = append(parts, summary)
	}
	if len(parts) == 0 {
		return ""
	}
	return "[Checkpoint]\n" + strings.Join(parts, "\n")
}

// antigravityToolBody says where a tool step type keeps its output.
type antigravityToolBody struct {
	field      int
	sourceType string
	output     func([]agProtoField) string
	// describe, when set, names the call for a step that recorded neither
	// output nor error.
	describe func([]agProtoField) string
}

var antigravityToolBodies = map[antigravityStepKind]antigravityToolBody{
	antigravityStepKindGeneric: {
		field: agCortexStepGenericField, sourceType: "GENERIC",
		output: decodeAntigravityGenericOutput,
	},
	antigravityStepKindViewFile: {
		field: agCortexStepViewFileField, sourceType: "VIEW_FILE",
		output: decodeAntigravityViewFileOutput,
	},
	antigravityStepKindRunCommand: {
		field: agCortexStepRunCommandField, sourceType: "RUN_COMMAND",
		output: decodeAntigravityRunCommandOutput,
	},
	antigravityStepKindCodeAction: {
		field: agCortexStepCodeActionField, sourceType: "CODE_ACTION",
		output: decodeAntigravityCodeActionOutput,
	},
	antigravityStepKindGrepSearch: {
		field: agCortexStepGrepSearchField, sourceType: "GREP_SEARCH",
		output: func(body []agProtoField) string {
			text, _ := agProtoFindSanitizedString(body, agGrepSearchRawOutputField)
			return text
		},
		describe: func(body []agProtoField) string {
			query, _ := agProtoFindSanitizedString(body, agGrepSearchQueryField)
			uri, _ := agProtoFindSanitizedString(body, agGrepSearchSearchPathURIField)
			if query == "" && uri == "" {
				return ""
			}
			return fmt.Sprintf("Search for query %q in path %s", query, uri)
		},
	},
	antigravityStepKindListDirectory: {
		field: agCortexStepListDirectoryField, sourceType: "LIST_DIRECTORY",
		output: func([]agProtoField) string { return "" },
		describe: func(body []agProtoField) string {
			uri, _ := agProtoFindSanitizedString(body, agListDirectoryPathURIField)
			if uri == "" {
				return ""
			}
			return "List directory: " + uri
		},
	},
}

// decodeAntigravityToolStep renders a step that ran a tool call as the call's
// result. A step type whose body this decoder does not read still answers the
// call its metadata names, with the step's error when it recorded one; its
// output is then missing until the brain transcript supplies it.
func decodeAntigravityToolStep(
	step antigravityStep,
	meta antigravityDecodedStepMeta,
	stepStatus antigravityStepStatus,
) antigravityDecodedStep {
	tool, known := antigravityToolBodies[step.kind]
	var body []agProtoField
	hasBody := false
	if known {
		body, hasBody = agProtoSubmessage(step.fields, tool.field)
	}
	ranCall := meta.ranCall()
	// Without a body, only a tool call shows that the step ran a tool.
	toolUseID := meta.toolUseID()
	if toolUseID == "" || (!hasBody && ranCall.ToolUseID == "") {
		return antigravityDecodedStep{structured: stepStatus.inProgress()}
	}

	var output string
	if hasBody {
		output = tool.output(body)
	}
	if output == "" {
		output = formatAntigravityStepError(step.fields)
	}
	outputMissing := output == ""
	if outputMissing && hasBody && tool.describe != nil {
		output = tool.describe(body)
	}
	if output == "" && stepStatus.inProgress() {
		return antigravityDecodedStep{structured: true, ranCall: ranCall}
	}
	resultStatus := ""
	if stepStatus == antigravityStepStatusError {
		resultStatus = "errored"
	}
	return antigravityDecodedStep{
		msg: antigravityToolResultCarrier(ParsedToolResult{
			ToolUseID: toolUseID,
			Source:    "tool_result",
			Status:    resultStatus,
		}, output, step.timestamp, tool.sourceType),
		decoded: true,
		// A generic step without a body lost its output when it was
		// cleared; other step types hold one this decoder cannot read.
		structured: hasBody || !outputMissing ||
			step.kind == antigravityStepKindGeneric,
		outputMissing: outputMissing,
		ranCall:       ranCall,
	}
}

// antigravityToolResultCarrier is the synthetic user message that carries a
// tool's output to its call. ingest.PairAndFilterContext drops it after
// pairing.
func antigravityToolResultCarrier(
	result ParsedToolResult, output string, ts time.Time, sourceType string,
) ParsedMessage {
	setAntigravityToolOutput(&result, output)
	return ParsedMessage{
		Role:         RoleUser,
		DialogueText: new(""),
		Timestamp:    ts,
		ToolResults:  []ParsedToolResult{result},
		SourceType:   sourceType,
	}
}

func setAntigravityToolOutput(result *ParsedToolResult, output string) {
	raw, _ := json.Marshal(output)
	result.ContentRaw = string(raw)
	result.ContentLength = len(output)
}

func decodeAntigravityGenericOutput(body []agProtoField) string {
	result, _ := agProtoSubmessage(body, agGenericStepResultField)
	text, _ := agProtoFindSanitizedString(result, agGenericStepResultTextField)
	return antigravityToolOutputText(text)
}

func decodeAntigravityViewFileOutput(body []agProtoField) string {
	text, _ := agProtoFindSanitizedString(body, agViewFileContentField)
	if text == "" {
		text, _ = agProtoFindSanitizedString(body, agViewFileRawContentField)
	}
	return text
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
// decoded from its typed body with a creation time (or has nothing to show
// yet, such as an in-progress placeholder). A step whose body is unknown or was
// cleared, and that the brain transcript did not complete, or one without a
// time returns false, so the session stays in summary mode.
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
