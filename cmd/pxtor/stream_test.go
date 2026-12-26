package main

import (
	"go/format"
	"go/parser"
	"go/token"
	"strings"
	"testing"
)

func TestGenerateStreamMethods(t *testing.T) {
	const src = `package sample
	import (
		ctx "github.com/nyan233/littlerpc/core/common/context"
		s "github.com/nyan233/littlerpc/core/stream"
		"time"
	)
	type Service struct{}
	func (*Service) Echo(*ctx.Context, int) (int,error) { return 1,nil }
	func (*Service) Watch(*ctx.Context,*s.Sender[time.Time],int) error { return nil }
	func (*Service) Upload(*ctx.Context,*s.Receiver[int]) (*int,error) {return nil,nil}
	func (*Service) Chat(*ctx.Context,*s.BidiServer[int,string]) error {return nil}
	`
	fileSet = token.NewFileSet()
	f, err := parser.ParseFile(fileSet, "service.go", src, 0)
	if err != nil {
		t.Fatal(err)
	}
	used := make(map[string]string)
	fns := getAllFunc(f, used, "Service", genSync, func(n string) bool { return n == "Service" }, false)
	before := createBeforeCode("sample", "Service", "Service", fns, used)
	code, err := format.Source([]byte(before + strings.Join(fns, "\n")))
	if err != nil {
		t.Fatalf("%v\n%s", err, before)
	}
	for _, want := range []string{"*stream.Receiver[time.Time]", "*stream.ClientStream[int, int]", "*stream.BidiClient[int, string]", "dst stream.Endpoint", "p.Request2(", "p.OpenStream("} {
		if !strings.Contains(string(code), want) {
			t.Fatalf("missing %s\n%s", want, code)
		}
	}
}
