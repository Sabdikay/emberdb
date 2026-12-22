package playground

import "testing"

func BenchmarkTorture(b *testing.B) {
	if _, err := Torture(b.N, 1, nil); err != nil {
		b.Fatal(err)
	}
}
