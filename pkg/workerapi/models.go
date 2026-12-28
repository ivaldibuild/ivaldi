package workerapi

// Limits of a ModelsReport, which keep it within the control plane's request
// limit of 1 MiB.
const (
	MaxReportedModels = 3000
	// MaxModelName is the longest model that an Agent may name.
	MaxModelName = 255
)

// ModelsReport is what a worker says of the models its keys can use. It
// replaces the worker's previous report.
type ModelsReport struct {
	Credentials []CredentialModels `json:"credentials" maxItems:"64"`
}

// CredentialModels are the models that one model credential's provider lists
// for its key.
type CredentialModels struct {
	Credential string   `json:"credential" maxLength:"255" doc:"The model credential's name"`
	Models     []string `json:"models" maxItems:"3000" doc:"As an Agent names them, provider/model, newest first"`
}
