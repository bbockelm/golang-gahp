package blah

import (
	"strings"

	"github.com/PelicanPlatform/classad/ast"
	"github.com/PelicanPlatform/classad/classad"
)

// CERequirements returns the `attr == literal` terms of the submit ad's
// CERequirements, keyed by lower-case attribute name.
//
// The gridmanager builds CERequirements from the job's own CERequirements
// (a list of attribute names, or an ad) as a conjunction of
// `attr == value` (INFNBatchJob::buildSubmitAd), and the blahp turns those
// terms into the requirements file its batch scripts read. It is how
// HTCondor-CE routes pass RequestCpus, RequestDisk and site attributes
// that the gridmanager does not copy into the submit ad itself.
func CERequirements(ad *classad.ClassAd) map[string]classad.Value {
	out := map[string]classad.Value{}
	e, ok := ad.Lookup("CERequirements")
	if !ok {
		return out
	}
	var walk func(ast.Expr)
	walk = func(n ast.Expr) {
		b, ok := n.(*ast.BinaryOp)
		if !ok {
			return
		}
		switch b.Op {
		case "&&":
			walk(b.Left)
			walk(b.Right)
		case "==", "=?=", "is": // the parser spells =?= as "is"
			ref, ok := b.Left.(*ast.AttributeReference)
			if !ok {
				return
			}
			var v classad.Value
			switch lit := b.Right.(type) {
			case *ast.StringLiteral:
				v = classad.NewStringValue(lit.Value)
			case *ast.IntegerLiteral:
				v = classad.NewIntValue(lit.Value)
			case *ast.RealLiteral:
				v = classad.NewRealValue(lit.Value)
			case *ast.BooleanLiteral:
				v = classad.NewBoolValue(lit.Value)
			default:
				return
			}
			out[strings.ToLower(ref.Name)] = v
		}
	}
	walk(e.AST())
	return out
}

// JobAttr looks name up as the backend should: a defined top-level
// attribute of the submit ad (which includes every REMOTE_<name> of the
// job), else the same name in CERequirements.
func JobAttr(ad *classad.ClassAd, name string) (classad.Value, bool) {
	if _, ok := ad.Lookup(name); ok {
		v := ad.EvaluateAttr(name)
		if !v.IsUndefined() && !v.IsError() {
			return v, true
		}
	}
	v, ok := CERequirements(ad)[strings.ToLower(name)]
	return v, ok
}

// JobNumber is JobAttr for a number: an integer, or a real.
func JobNumber(ad *classad.ClassAd, name string) (float64, bool) {
	v, ok := JobAttr(ad, name)
	if !ok {
		return 0, false
	}
	if n, err := v.IntValue(); err == nil {
		return float64(n), true
	}
	if f, err := v.RealValue(); err == nil {
		return f, true
	}
	return 0, false
}

// JobString is JobAttr for a string.
func JobString(ad *classad.ClassAd, name string) (string, bool) {
	v, ok := JobAttr(ad, name)
	if !ok {
		return "", false
	}
	s, err := v.StringValue()
	return s, err == nil
}
