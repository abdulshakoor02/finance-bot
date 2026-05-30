package ai

import (
	"encoding/json"
)

// ToolInput represents the input passed to a tool
type ToolInput struct {
	Text    string `json:"text,omitempty"`
	Period  string `json:"period,omitempty"`
	Product string `json:"product,omitempty"`
}

// ParseToolInput parses JSON input into ToolInput
func ParseToolInput(input string) (*ToolInput, error) {
	var toolInput ToolInput
	if err := json.Unmarshal([]byte(input), &toolInput); err != nil {
		return &ToolInput{Text: input}, nil
	}
	return &toolInput, nil
}