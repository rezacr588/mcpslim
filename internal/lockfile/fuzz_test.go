package lockfile

import "testing"

func FuzzDecode(f *testing.F) {
	f.Add([]byte(`{"version":2,"servers":{"fs":{"tools":{"read_file":{"sha256":"abc","approved_at":"2026-01-01T00:00:00Z"}}}}}`))
	f.Add([]byte(`{"version":1,"servers":{}}`))
	f.Add([]byte(`{"version":99,"servers":{}}`))
	f.Add([]byte(`{"version":2,"servers":{"fs":null}}`))
	f.Add([]byte(`[]`))
	f.Fuzz(func(t *testing.T, data []byte) {
		if len(data) > 64<<10 {
			return
		}
		var l Lock
		_ = decode(data, "fuzz.lock", &l)
	})
}
