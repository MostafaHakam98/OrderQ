package gemini

// The prompts and response schemas are the task itself, not Gemini's: other
// model adapters (model/openai) send the same ones, so every model is asked
// the same thing. Schemas are in Gemini's OpenAPI subset (types in upper case,
// propertyOrdering).

// InterpretPrompt is the system prompt for reading one chat message.
func InterpretPrompt() string { return systemPrompt }

// ReceiptPrompt is the system prompt for reading a receipt photo.
func ReceiptPrompt() string { return receiptPrompt }

// InterpretSchema is the response schema for api.Interpretation.
func InterpretSchema() map[string]any { return schema() }

// ReceiptSchema is the response schema for api.Receipt.
func ReceiptSchema() map[string]any { return receiptSchema() }
