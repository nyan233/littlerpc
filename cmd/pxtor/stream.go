package main

import (
	"fmt"
	"strings"
)

// The second argument is injected on the server. It is the return value of
// the proxy, with request/response order preserved for bidirectional calls.
func streamMethod(receiver, method, path string, in, out []Argument) string {
	if len(in) < 2 || !strings.HasPrefix(in[1].Type, "*stream.") {
		return ""
	}
	kind, params, generic := strings.Cut(in[1].Type, "[")
	if !generic {
		return ""
	}
	params = strings.TrimSuffix(params, "]")
	var endpoint string
	args, req := "ctx *rpcctx.Context", "nil"
	invalid := func() { panic(fmt.Sprintf("invalid streaming signature for %s", path)) }
	switch kind {
	case "*stream.Sender":
		if len(in) != 3 || len(out) != 1 {
			invalid()
		}
		endpoint = "stream.Receiver[" + params + "]"
		args += ", req " + in[2].Type
		req = "req"
	case "*stream.Receiver":
		if len(in) != 2 || len(out) != 2 {
			invalid()
		}
		endpoint = "stream.ClientStream[" + params + ", " + strings.TrimPrefix(out[0].Type, "*") + "]"
	case "*stream.BidiServer":
		if len(in) != 2 || len(out) != 1 {
			invalid()
		}
		endpoint = "stream.BidiClient[" + params + "]"
	default:
		invalid()
	}
	if in[0].Type != "*rpcctx.Context" || out[len(out)-1].Type != "error" {
		invalid()
	}
	return fmt.Sprintf(`func (p %s) %s(%s, opts ...client.CallOption) (*%s,error) {
		out := new(%s)
		if err := p.OpenStream(%q,opts,ctx,%s,out);err!=nil {
			return nil,err
		}
		return out,nil
	}`, GetTypeName(receiver), method, args, endpoint, endpoint, path, req)
}
