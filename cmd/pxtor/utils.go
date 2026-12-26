package main

import (
	"errors"
	"fmt"
	"go/ast"
	"go/format"
	"strings"
)

// Use the Go printer for generic arguments, nested types and import aliases.
// Standardize the two runtime aliases across files belonging to a service.
func methodArgs(fields *ast.FieldList, imports, used map[string]string) []Argument {
	if fields == nil {
		return nil
	}
	var args []Argument
	for _, f := range fields.List {
		ast.Inspect(f.Type, func(n ast.Node) bool {
			sel, ok := n.(*ast.SelectorExpr)
			if !ok {
				return true
			}
			ident, ok := sel.X.(*ast.Ident)
			if !ok {
				return true
			}
			path, ok := imports[ident.Name]
			if !ok {
				return true
			}
			switch path {
			case "github.com/nyan233/littlerpc/core/stream":
				ident.Name = "stream"
			case "github.com/nyan233/littlerpc/core/common/context":
				ident.Name = "rpcctx"
			}
			used[ident.Name] = path
			return true
		})
		var typ strings.Builder
		if err := format.Node(&typ, fileSet, f.Type); err != nil {
			panic(err)
		}
		if len(f.Names) == 0 {
			args = append(args, Argument{Type: typ.String()})
		}
		for _, name := range f.Names {
			args = append(args, Argument{Name: name.Name, Type: typ.String()})
		}
	}
	return args
}
func writeDefaultValue(str string) (string, error) {
	// 切片和指针类型直接返回nil
	if str[0] == '*' || (str[0] == '[' && str[1] == ']') {
		return "nil", nil
	}
	switch str {
	case "int8", "int16", "uint16":
		return "", errors.New("no support type")
	case "uint8", "byte", "int32", "int64", "uint32", "uint64", "int":
		return "0", nil
	case "string":
		return `""`, nil
	case "bool":
		return "false", nil
	default:
		// littlerpc不支持chan类型的参数
		if str[:4] == "chan" {
			return "", errors.New("no support type")
		}
		// map类型也返回nil
		if str[:3] == "map" {
			return "nil", nil
		}
		// 是数组并非是切片
		if str[0] == '[' && str[1] != ']' {
			return str + "{}", nil
		}
		// 默认被设定为struct类型
		return str + "{}", nil
	}
}

// 根据方法集生成对应的接口
// Example : type dd interface {Say();Sel();}
func createInterface(typeName string, methods []string) string {
	var sb strings.Builder
	_, _ = fmt.Fprintf(&sb, "type %s interface {", typeName)
	for _, method := range methods {
		sb.WriteString(method)
		sb.WriteString(";")
	}
	return sb.String()
}
