package brief

import "encoding/json"

// ES mappings live in the index definition. Only the optional composite
// field needs a shard-level setting. Read the old disabled _all flag too.
type indexMapping struct {
	All bool `json:"all"`
}

func buildMapping(raw []byte) (*indexMapping, error) {
	var m indexMapping
	if len(raw) > 0 {
		var old struct {
			Default *struct {
				Properties map[string]struct {
					Enabled bool `json:"enabled"`
				} `json:"properties"`
			} `json:"default_mapping"`
		}
		if err := json.Unmarshal(raw, &old); err != nil {
			return nil, err
		}
		if old.Default != nil {
			f, ok := old.Default.Properties["_all"]
			m.All = !ok || f.Enabled
		}
		if err := json.Unmarshal(raw, &m); err != nil {
			return nil, err
		}
	}
	return &m, nil
}

func withAllField(raw []byte, on bool) ([]byte, error) {
	m, err := buildMapping(raw)
	if err != nil {
		return nil, err
	}
	m.All = on
	return json.Marshal(m)
}
