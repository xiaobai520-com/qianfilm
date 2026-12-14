package worker

import "crypto/rand"

// providerNewID 与 provider.NewID 等价（避免 worker 直接依赖 provider 内部符号）。
func providerNewID() string {
	b := make([]byte, 16)
	_, _ = rand.Read(b)
	const hexdigits = "0123456789abcdef"
	out := make([]byte, 32)
	for i, v := range b {
		out[i*2] = hexdigits[v>>4]
		out[i*2+1] = hexdigits[v&15]
	}
	return string(out)
}
