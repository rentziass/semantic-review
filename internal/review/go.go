package review

import (
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"strconv"
)

type symbol struct {
	kind     string
	name     string
	location Location
	source   string
	start    int
	end      int
	alias    string
}

type importGroup struct {
	names []string
	spans []sourceSpan
}

type sourceSpan struct {
	start int
	end   int
}

type parsedFile struct {
	packageName  string
	symbols      []symbol
	imports      []symbol
	importGroups []importGroup
}

func declarations(source []byte, path string) (parsedFile, error) {
	if len(source) == 0 {
		return parsedFile{}, nil
	}
	positions := token.NewFileSet()
	file, err := parser.ParseFile(positions, path, source, parser.ParseComments)
	result := parsedFile{}
	if file != nil && file.Name != nil {
		result.packageName = file.Name.Name
	}
	if err != nil {
		return result, fmt.Errorf("parsing declarations: %w", err)
	}
	position := func(pos token.Pos) token.Position {
		return positions.PositionFor(pos, false)
	}
	symbols := []symbol{}
	add := func(kind, name string, node ast.Node, doc *ast.CommentGroup, namePosition token.Pos) {
		start, end := node.Pos(), node.End()
		if doc != nil {
			start = doc.Pos()
		}
		for _, comment := range file.Comments {
			if comment.Pos() >= end && position(comment.Pos()).Line == position(end).Line {
				end = comment.End()
			}
		}
		symbols = append(symbols, symbol{
			kind: kind,
			name: name,
			location: Location{
				Path:       path,
				StartLine:  position(start).Line,
				EndLine:    position(end).Line,
				NameLine:   position(namePosition).Line,
				NameColumn: position(namePosition).Column,
			},
			source: string(source[position(start).Offset:position(end).Offset]),
			start:  position(start).Offset,
			end:    position(end).Offset,
		})
	}
	for _, declaration := range file.Decls {
		switch declaration := declaration.(type) {
		case *ast.FuncDecl:
			kind, name := "function", declaration.Name.Name
			if declaration.Recv != nil && len(declaration.Recv.List) == 1 {
				receiver := receiverName(declaration.Recv.List[0].Type)
				if receiver == "" {
					continue
				}
				kind, name = "method", receiver+"."+name
			}
			add(kind, name, declaration, declaration.Doc, declaration.Name.Pos())
		case *ast.GenDecl:
			if declaration.Tok == token.IMPORT {
				start := position(declaration.TokPos).Offset
				group := importGroup{spans: []sourceSpan{{start: start, end: start + len("import")}}}
				if declaration.Lparen.IsValid() {
					left, right := position(declaration.Lparen).Offset, position(declaration.Rparen).Offset
					group.spans = append(group.spans, sourceSpan{start: left, end: left + 1}, sourceSpan{start: right, end: right + 1})
				}
				for _, item := range declaration.Specs {
					spec := item.(*ast.ImportSpec)
					name, err := strconv.Unquote(spec.Path.Value)
					if err != nil {
						return result, fmt.Errorf("reading import path: %w", err)
					}
					doc := spec.Doc
					if !declaration.Lparen.IsValid() {
						doc = declaration.Doc
					}
					add("import", name, spec, doc, spec.Path.Pos())
					imported := symbols[len(symbols)-1]
					symbols = symbols[:len(symbols)-1]
					if spec.Name != nil {
						imported.alias = spec.Name.Name
					}
					result.imports = append(result.imports, imported)
					group.names = append(group.names, name)
				}
				result.importGroups = append(result.importGroups, group)
				continue
			}
			for _, spec := range declaration.Specs {
				switch spec := spec.(type) {
				case *ast.TypeSpec:
					kind := "type"
					switch spec.Type.(type) {
					case *ast.StructType:
						kind = "struct"
					case *ast.InterfaceType:
						kind = "interface"
					}
					node, doc := declarationNode(declaration, spec, spec.Doc)
					add(kind, spec.Name.Name, node, doc, spec.Name.Pos())
				case *ast.ValueSpec:
					kind := "variable"
					if declaration.Tok == token.CONST {
						kind = "constant"
					}
					node, doc := declarationNode(declaration, spec, spec.Doc)
					for _, name := range spec.Names {
						if name.Name == "_" {
							continue
						}
						add(kind, name.Name, node, doc, name.Pos())
					}
				}
			}
		}
	}
	result.symbols = symbols
	return result, nil
}

func declarationNode(declaration *ast.GenDecl, spec ast.Spec, doc *ast.CommentGroup) (ast.Node, *ast.CommentGroup) {
	if !declaration.Lparen.IsValid() {
		return declaration, declaration.Doc
	}
	return spec, doc
}

func receiverName(expression ast.Expr) string {
	switch expression := expression.(type) {
	case *ast.Ident:
		return expression.Name
	case *ast.StarExpr:
		return receiverName(expression.X)
	case *ast.IndexExpr:
		return receiverName(expression.X)
	case *ast.IndexListExpr:
		return receiverName(expression.X)
	case *ast.ParenExpr:
		return receiverName(expression.X)
	}
	return ""
}
