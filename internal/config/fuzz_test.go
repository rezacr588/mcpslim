package config

import "testing"

func FuzzDecodeConfig(f *testing.F) {
	f.Add([]byte(`{"schemaVersion":1,"servers":{"fs":{"command":"npx","args":["-y","pkg","."],"dir":"."}},"router":{"topK":5},"sandbox":{"denyNetwork":true},"lockfile":"mcpslim.lock"}`))
	f.Add([]byte(`{"servers":{}}`))
	f.Add([]byte(`{"bogus":1}`))
	f.Add([]byte(`{"schemaVersion":2}`))
	f.Add([]byte(`[]`))
	f.Fuzz(func(t *testing.T, data []byte) {
		if len(data) > 64<<10 {
			return
		}
		cfg := &Config{}
		if err := decodeConfig(data, cfg); err != nil {
			return
		}
		cfg.applyDefaults(".")
		if err := cfg.Validate(); err != nil {
			return
		}
	})
}
