package delivery

// Events a Build records. Each carries the Build as it is after the change.

// BuildRecorded is recorded when a Build is first recorded, from a CI
// report or from what the runtime agent saw running.
type BuildRecorded struct {
	Build BuildSnapshot `json:"build"`
}

// BuildReported is recorded when CI reports a Build the runtime agent saw first,
// filling in its commit, ref, and CI details.
type BuildReported struct {
	Build BuildSnapshot `json:"build"`
}

// BuildTagsAdded is recorded when a CI report of a CI-reported Build names
// tags it did not have, as when CI tags the same image again.
type BuildTagsAdded struct {
	Build BuildSnapshot `json:"build"`
}

func (BuildRecorded) EventName() string  { return "delivery.v1.build.recorded" }
func (BuildReported) EventName() string  { return "delivery.v1.build.reported" }
func (BuildTagsAdded) EventName() string { return "delivery.v1.build.tags_added" }
