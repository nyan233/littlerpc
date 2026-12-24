package main

import (
	"github.com/gogo/protobuf/proto"
	"github.com/nyan233/littlerpc/core/middle/codec"
)

type protobuf struct{}

func (protobuf) Scheme() string                  { return "protobuf" }
func (protobuf) Marshal(v any) ([]byte, error)   { return proto.Marshal(v.(proto.Message)) }
func (protobuf) Unmarshal(b []byte, v any) error { return proto.Unmarshal(b, v.(proto.Message)) }

func init() { codec.Register(protobuf{}) }
