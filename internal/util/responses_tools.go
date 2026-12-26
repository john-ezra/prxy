package util

import (
	"fmt"
	"strings"

	"github.com/MoeForge/moego/ojson"
)

// ResponsesToolIdentity represents the resolved identity of a tool in OpenAI Responses format.
type ResponsesToolIdentity struct {
	Name       string
	Namespace  string
	Custom     bool
	ApplyPatch bool // Resolved from the winning original declaration, never from the upstream name.
	ToolSearch bool // Marks the function shim standing in for a client-executed tool_search declaration.
}

const (
	// ResponsesToolSearchType is the Responses tool type for deferred tool discovery.
	ResponsesToolSearchType = "tool_search"
	// ResponsesToolSearchExecutionClient marks a tool_search that the client executes itself.
	ResponsesToolSearchExecutionClient = "client"
	// ResponsesToolSearchFunctionName is the function name exposed to providers
	// that have no native tool_search support.
	ResponsesToolSearchFunctionName = "tool_search"
	// ResponsesClientToolSearchKey is the internal forwardMap key for the
	// client-executed tool_search shim. The leading NUL byte cannot appear in a
	// JSON identifier, preventing collisions with user-declared tool names.
	ResponsesClientToolSearchKey = "\x00client_tool_search"
	// ResponsesToolSearchCallType is the Responses item type for a tool_search invocation.
	ResponsesToolSearchCallType = "tool_search_call"
	// ResponsesToolSearchOutputType is the Responses input item carrying discovered tools.
	ResponsesToolSearchOutputType = "tool_search_output"
	// ResponsesDiscoveredToolPriority ranks tools loaded by tool_search_output after declared tools.
	ResponsesDiscoveredToolPriority = 2

	responsesToolSearchDefaultParameters = `{"type":"object","properties":{"query":{"type":"string","description":"Search query for deferred tools."},"limit":{"type":"number","description":"Maximum number of tools to return."}},"required":["query"],"additionalProperties":false}`
)

// ResponsesToolDescriptor is an internal representation of a tool declaration in a Responses request.
type ResponsesToolDescriptor struct {
	Name           string // Qualified name (e.g. "functions__exec" or "exec")
	LocalName      string // Local name without namespace (e.g. "exec")
	Namespace      string // Namespace if any (e.g. "functions")
	ToolType       string // "function", "custom", etc.
	Tool           ojson.Result
	SourcePriority int  // 0 for top-level tools, 1 for additional_tools, 2 for tool_search_output
	Direct         bool // true if declared directly, false if declared as namespace child
	Order          int  // original discovery order
	ClientSearch   bool // true for a client-executed tool_search declaration
}

// QualifyResponsesNamespaceToolName qualifies a child tool name with its namespace.
func QualifyResponsesNamespaceToolName(namespaceName, childName string) string {
	childName = strings.TrimSpace(childName)
	namespaceName = strings.TrimSpace(namespaceName)
	if childName == "" || namespaceName == "" || strings.HasPrefix(childName, "mcp__") {
		return childName
	}
	if childName == namespaceName || strings.HasPrefix(childName, namespaceName+"__") {
		return childName
	}
	if strings.HasSuffix(namespaceName, "__") {
		return namespaceName + childName
	}
	return namespaceName + "__" + childName
}

func responsesToolSources(root ojson.Result, includeClientToolSearch bool) []struct {
	tools    ojson.Result
	priority int
} {
	return responsesToolSourcesFromGetter(root.Get, includeClientToolSearch)
}

func responsesToolSourcesFromGetter(get func(string) ojson.Result, includeClientToolSearch bool) []struct {
	tools    ojson.Result
	priority int
} {
	if get == nil {
		return nil
	}
	var sources []struct {
		tools    ojson.Result
		priority int
	}
	appendSource := func(tools ojson.Result, priority int) {
		if tools.Exists() && tools.IsArray() {
			sources = append(sources, struct {
				tools    ojson.Result
				priority int
			}{tools: tools, priority: priority})
		}
	}
	appendSource(get("tools"), 0)
	input := get("input")
	hasInputArray := input.Exists() && input.IsArray()
	if hasInputArray {
		input.ForEach(func(_, item ojson.Result) bool {
			if item.Get("type").String() == "additional_tools" {
				appendSource(item.Get("tools"), 1)
			}
			return true
		})
	}
	appendSource(get("additional_tools"), 1)
	if hasInputArray && includeClientToolSearch {
		input.ForEach(func(_, item ojson.Result) bool {
			if item.Get("type").String() == ResponsesToolSearchOutputType && IsResponsesClientToolSearchItem(item) {
				appendSource(item.Get("tools"), ResponsesDiscoveredToolPriority)
			}
			return true
		})
	}
	return sources
}

// IsResponsesClientToolSearchDeclaration reports whether a tool declaration is
// a client-executed Responses tool_search.
func IsResponsesClientToolSearchDeclaration(tool ojson.Result) bool {
	return strings.TrimSpace(tool.Get("type").String()) == ResponsesToolSearchType &&
		strings.TrimSpace(tool.Get("execution").String()) == ResponsesToolSearchExecutionClient
}

// IsResponsesClientToolSearchItem reports whether a tool_search_call or
// tool_search_output input item belongs to client-executed tool search.
// Hosted server search explicitly sets execution to "server".
func IsResponsesClientToolSearchItem(item ojson.Result) bool {
	execution := strings.TrimSpace(item.Get("execution").String())
	return execution == "" || execution == ResponsesToolSearchExecutionClient
}

func responsesToolName(tool ojson.Result) string {
	if name := strings.TrimSpace(tool.Get("name").String()); name != "" {
		return name
	}
	return strings.TrimSpace(tool.Get("function.name").String())
}

// ResponsesToolDescription extracts the description from a tool or function object.
func ResponsesToolDescription(tool ojson.Result) string {
	if description := tool.Get("description").String(); description != "" {
		return description
	}
	return tool.Get("function.description").String()
}

// ResponsesCustomToolDescription returns the description for a bridged
// non-apply_patch Responses custom tool. When format.type is "grammar" with a
// non-empty definition, the JSON input wrapper contract and grammar definition
// are appended so cross-protocol translators do not silently drop constraints.
func ResponsesCustomToolDescription(tool ojson.Result) string {
	description := ResponsesToolDescription(tool)
	format := tool.Get("format")
	if !format.IsObject() || !strings.EqualFold(strings.TrimSpace(format.Get("type").String()), "grammar") {
		return description
	}
	syntax := strings.TrimSpace(format.Get("syntax").String())
	definition := format.Get("definition").String()
	if definition == "" {
		if nested := format.Get("grammar"); nested.IsObject() {
			if syntax == "" {
				syntax = strings.TrimSpace(nested.Get("syntax").String())
			}
			definition = nested.Get("definition").String()
		}
	}
	if definition == "" {
		return description
	}
	header := "Input grammar:"
	if syntax != "" {
		header = fmt.Sprintf("Input grammar (%s):", syntax)
	}
	guidance := "Call this tool with a JSON object whose input field matches the following grammar.\n\n" + header + "\n" + definition
	if strings.TrimSpace(description) == "" {
		return guidance
	}
	return strings.TrimRight(description, " \t\r\n") + "\n\n" + guidance
}

func responsesToolDescription(tool ojson.Result) string {
	return ResponsesToolDescription(tool)
}

// ResponsesToolParameters extracts the schema/parameters from a tool or function object.
func ResponsesToolParameters(tool ojson.Result) ojson.Result {
	for _, path := range []string{
		"parameters",
		"parametersJsonSchema",
		"input_schema",
		"function.parameters",
		"function.parametersJsonSchema",
	} {
		if parameters := tool.Get(path); parameters.Exists() {
			return parameters
		}
	}
	return ojson.Result{}
}

func responsesToolParameters(tool ojson.Result) ojson.Result {
	return ResponsesToolParameters(tool)
}

// CollectResponsesToolDescriptors extracts all tool descriptors from a Responses request root.
func CollectResponsesToolDescriptors(root ojson.Result) []ResponsesToolDescriptor {
	return collectResponsesToolDescriptors(root, false)
}

// CollectResponsesToolDescriptorsDoc extracts all tool descriptors from a Responses request doc.
func CollectResponsesToolDescriptorsDoc(doc *ojson.Doc) []ResponsesToolDescriptor {
	if doc == nil || doc.Len() == 0 {
		return nil
	}
	return collectResponsesToolDescriptorsFromGetter(doc.Get, false)
}

func collectResponsesToolDescriptors(root ojson.Result, includeClientToolSearch bool) []ResponsesToolDescriptor {
	return collectResponsesToolDescriptorsFromGetter(root.Get, includeClientToolSearch)
}

func collectResponsesToolDescriptorsFromGetter(get func(string) ojson.Result, includeClientToolSearch bool) []ResponsesToolDescriptor {
	var descriptors []ResponsesToolDescriptor
	appendDescriptor := func(tool ojson.Result, name, localName, namespace string, toolType string, sourcePriority int, direct bool, clientSearch bool) {
		if name == "" {
			return
		}
		descriptors = append(descriptors, ResponsesToolDescriptor{
			Name:           name,
			LocalName:      localName,
			Namespace:      namespace,
			ToolType:       toolType,
			Tool:           tool,
			SourcePriority: sourcePriority,
			Direct:         direct,
			Order:          len(descriptors),
			ClientSearch:   clientSearch,
		})
	}
	appendNamespaceChildren := func(namespaceTool ojson.Result, sourcePriority int) {
		namespaceName := strings.TrimSpace(namespaceTool.Get("name").String())
		children := namespaceTool.Get("tools")
		if !children.Exists() || !children.IsArray() {
			children = namespaceTool.Get("children")
		}
		if !children.Exists() || !children.IsArray() {
			return
		}
		children.ForEach(func(_, child ojson.Result) bool {
			childName := responsesToolName(child)
			if childName == "" {
				return true
			}
			qualifiedName := QualifyResponsesNamespaceToolName(namespaceName, childName)
			switch strings.TrimSpace(child.Get("type").String()) {
			case "", "function":
				appendDescriptor(child, qualifiedName, childName, namespaceName, "function", sourcePriority, false, false)
			case "custom":
				appendDescriptor(child, qualifiedName, childName, namespaceName, "custom", sourcePriority, false, false)
			}
			return true
		})
	}
	for _, source := range responsesToolSourcesFromGetter(get, includeClientToolSearch) {
		source.tools.ForEach(func(_, tool ojson.Result) bool {
			toolType := strings.TrimSpace(tool.Get("type").String())
			switch toolType {
			case "", "function":
				name := responsesToolName(tool)
				appendDescriptor(tool, name, name, "", "function", source.priority, true, false)
			case "custom":
				name := responsesToolName(tool)
				appendDescriptor(tool, name, name, "", "custom", source.priority, true, false)
			case "namespace":
				appendNamespaceChildren(tool, source.priority)
			case ResponsesToolSearchType:
				if includeClientToolSearch && source.priority < ResponsesDiscoveredToolPriority && IsResponsesClientToolSearchDeclaration(tool) {
					appendDescriptor(tool, ResponsesToolSearchFunctionName, ResponsesToolSearchFunctionName, "", ResponsesToolSearchType, source.priority, true, true)
				}
			}
			return true
		})
	}

	if !includeClientToolSearch || !responsesHasClientToolSearch(descriptors) {
		return descriptors
	}
	kept := make([]ResponsesToolDescriptor, 0, len(descriptors))
	for _, descriptor := range descriptors {
		if !descriptor.ClientSearch && descriptor.SourcePriority != ResponsesDiscoveredToolPriority && descriptor.Tool.Get("defer_loading").Bool() {
			continue
		}
		descriptor.Order = len(kept)
		kept = append(kept, descriptor)
	}
	return kept
}

func responsesHasClientToolSearch(descriptors []ResponsesToolDescriptor) bool {
	for i := range descriptors {
		if descriptors[i].ClientSearch {
			return true
		}
	}
	return false
}

func responsesToolDescriptorPrecedes(left, right ResponsesToolDescriptor) bool {
	if left.SourcePriority != right.SourcePriority {
		return left.SourcePriority < right.SourcePriority
	}
	if left.Direct != right.Direct {
		return left.Direct
	}
	return left.Order < right.Order
}

// CollectResponsesToolWinners collects deduplicated winning descriptors for each qualified tool name.
func CollectResponsesToolWinners(root ojson.Result) map[string]ResponsesToolDescriptor {
	return collectResponsesToolWinnersFromDescriptors(CollectResponsesToolDescriptors(root))
}

// CollectResponsesToolWinnersDoc collects deduplicated winning descriptors from doc.
func CollectResponsesToolWinnersDoc(doc *ojson.Doc) map[string]ResponsesToolDescriptor {
	return collectResponsesToolWinnersFromDescriptors(CollectResponsesToolDescriptorsDoc(doc))
}

func collectResponsesToolWinnersFromDescriptors(descriptors []ResponsesToolDescriptor) map[string]ResponsesToolDescriptor {
	winners := map[string]ResponsesToolDescriptor{}
	for _, descriptor := range descriptors {
		current, exists := winners[descriptor.Name]
		if !exists || responsesToolDescriptorPrecedes(descriptor, current) {
			winners[descriptor.Name] = descriptor
		}
	}
	return winners
}

// UnwrapResponsesCustomToolInput extracts the raw input string from custom tool arguments JSON or plain string.
func UnwrapResponsesCustomToolInput(arguments string) string {
	arguments = strings.TrimSpace(arguments)
	if arguments == "" || arguments == "{}" {
		return ""
	}
	if ojson.Valid(arguments) {
		parsed := ojson.Parse(arguments)
		if v := parsed.Get("input"); v.Exists() {
			if v.Type == ojson.String {
				return v.String()
			}
			return v.Raw
		}
		if parsed.Type == ojson.String {
			return parsed.String()
		}
	}
	return arguments
}
