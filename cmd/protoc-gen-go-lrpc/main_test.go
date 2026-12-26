package main

import (
	"strings"
	"testing"

	"google.golang.org/protobuf/compiler/protogen"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protodesc"
	"google.golang.org/protobuf/types/descriptorpb"
	"google.golang.org/protobuf/types/known/emptypb"
	"google.golang.org/protobuf/types/pluginpb"
)

func TestGenerateImportedStreamTypes(t *testing.T) {
	empty := protodesc.ToFileDescriptorProto(emptypb.File_google_protobuf_empty_proto)
	file := &descriptorpb.FileDescriptorProto{
		Name: proto.String("watch.proto"), Package: proto.String("watch"),
		Syntax: proto.String("proto3"), Dependency: []string{empty.GetName()},
		Options: &descriptorpb.FileOptions{GoPackage: proto.String("example.org/watch")},
		Service: []*descriptorpb.ServiceDescriptorProto{{Name: proto.String("Service")}},
	}
	for bits, name := range []string{"List", "Put", "Watch", "Chat"} {
		s := file.Service[0]
		s.Method = append(s.Method, &descriptorpb.MethodDescriptorProto{
			Name: proto.String(name), InputType: proto.String(".google.protobuf.Empty"), OutputType: proto.String(".google.protobuf.Empty"),
			ClientStreaming: proto.Bool(bits&1 != 0), ServerStreaming: proto.Bool(bits&2 != 0),
		})
	}
	request := &pluginpb.CodeGeneratorRequest{
		ProtoFile:      []*descriptorpb.FileDescriptorProto{empty, file},
		FileToGenerate: []string{empty.GetName(), file.GetName()},
	}
	run := func() *pluginpb.CodeGeneratorResponse {
		p, err := (protogen.Options{}).New(request)
		if err != nil {
			t.Fatal(err)
		}
		if err := generate(p); err != nil {
			t.Fatal(err)
		}
		resp := p.Response()
		if resp.GetError() != "" || len(resp.File) != 2 {
			t.Fatalf("unexpected output: %v (%d files)", resp.GetError(), len(resp.File))
		}
		return resp
	}
	resp := run()
	if !proto.Equal(resp, run()) {
		t.Fatal("generator output changed without any input changes")
	}
	proxy, server := resp.File[0].GetContent(), resp.File[1].GetContent()
	if strings.Count(proxy, "p.caller.OpenStream(") != 3 || strings.Count(proxy, "p.caller.Request2(") != 1 {
		t.Fatal(proxy)
	}
	for _, name := range []string{"Receiver[emptypb.Empty]", "ClientStream[emptypb.Empty, emptypb.Empty]", "BidiClient[emptypb.Empty, emptypb.Empty]"} {
		if !strings.Contains(proxy, name) {
			t.Errorf("missing proxy type %s", name)
		}
	}
	for _, name := range []string{"Sender[emptypb.Empty]", "Receiver[emptypb.Empty]", "BidiServer[emptypb.Empty, emptypb.Empty]"} {
		if strings.Count(server, name) != 2 {
			t.Errorf("missing server interface or unimplemented stub for %s", name)
		}
	}
}
