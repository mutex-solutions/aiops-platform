// SPDX-License-Identifier: Apache-2.0

package driver

import (
	"fmt"
	"regexp"
	"strings"

	sql "github.com/mutex-solutions/aiops-platform/sdk/def/sql/v0"
)

type Param struct {
	Field  int
	Column string
}

type Statement struct {
	SQL    string
	Params []Param
}

var identRE = regexp.MustCompile(`^[a-z_][a-z0-9_]*$`)

func ident(s string) (string, error) {
	if len(s) == 0 || len(s) > 63 || !identRE.MatchString(s) {
		return "", fmt.Errorf("driver: identifier %q is not a lowercase SQL identifier of at most 63 bytes", s)
	}
	return `"` + s + `"`, nil
}

func idents(cols []string) (string, error) {
	out := make([]string, len(cols))
	for i, c := range cols {
		q, err := ident(c)
		if err != nil {
			return "", err
		}
		out[i] = q
	}
	return strings.Join(out, ", "), nil
}

func Generate(d sql.Descriptor) (Statement, error) {
	return generate(d, false)
}

func generate(d sql.Descriptor, stamp bool) (Statement, error) {
	if d.Table == "" {
		return Statement{}, fmt.Errorf("driver: descriptor %q has no table", d.Name)
	}
	table, err := ident(d.Table)
	if err != nil {
		return Statement{}, err
	}
	byCol := map[string]sql.Field{}
	for _, f := range d.Input {
		byCol[f.Column] = f
	}
	var params []Param
	pos := map[string]int{}
	bind := func(col string) (string, error) {
		if n, ok := pos[col]; ok {
			return fmt.Sprintf("$%d", n), nil
		}
		f, ok := byCol[col]
		if !ok {
			return "", fmt.Errorf("driver: %s: column %q has no input field", d.Name, col)
		}
		params = append(params, Param{Field: f.Index, Column: col})
		n := len(params)
		pos[col] = n
		return fmt.Sprintf("$%d", n), nil
	}
	where := func(cols []string) (string, error) {
		var parts []string
		for _, c := range cols {
			q, err := ident(c)
			if err != nil {
				return "", err
			}
			p, err := bind(c)
			if err != nil {
				return "", err
			}
			parts = append(parts, q+" = "+p)
		}
		return strings.Join(parts, " AND "), nil
	}
	filterWhere := func(filters []sql.Filter) (string, error) {
		var parts []string
		for _, f := range filters {
			q, err := ident(f.Column)
			if err != nil {
				return "", err
			}
			p, err := bind(f.Column)
			if err != nil {
				return "", err
			}
			op, ok := map[sql.FilterOp]string{
				sql.FilterEqual: "=", sql.FilterLess: "<", sql.FilterLessOrEqual: "<=",
				sql.FilterGreater: ">", sql.FilterGreaterOrEqual: ">=",
			}[f.Op]
			if !ok {
				return "", fmt.Errorf("driver: %s: unknown filter operation %q", d.Name, f.Op)
			}
			parts = append(parts, q+" "+op+" "+p)
		}
		return strings.Join(parts, " AND "), nil
	}
	returning := func() (string, error) {
		if len(d.Output) == 0 {
			return "", nil
		}
		cols := make([]string, len(d.Output))
		for i, f := range d.Output {
			q, err := ident(f.Column)
			if err != nil {
				return "", err
			}
			cols[i] = q
		}
		return " RETURNING " + strings.Join(cols, ", "), nil
	}
	selectList := func() (string, error) {
		if len(d.Output) == 0 {
			return "", fmt.Errorf("driver: %s: output struct has no mapped fields", d.Name)
		}
		cols := make([]string, len(d.Output))
		for i, f := range d.Output {
			q, err := ident(f.Column)
			if err != nil {
				return "", err
			}
			cols[i] = q
		}
		return strings.Join(cols, ", "), nil
	}
	var sqlText string
	switch d.Kind {
	case sql.KindInsert, sql.KindUpsert:
		cols := make([]string, len(d.Input))
		vals := make([]string, len(d.Input))
		for i, f := range d.Input {
			q, err := ident(f.Column)
			if err != nil {
				return Statement{}, err
			}
			cols[i] = q
			p, err := bind(f.Column)
			if err != nil {
				return Statement{}, err
			}
			vals[i] = p
		}
		if stamp {
			cols = append(cols, `"tenant_id"`)
			vals = append(vals, fmt.Sprintf("$%d", len(params)+1))
		}
		ret, err := returning()
		if err != nil {
			return Statement{}, err
		}
		sqlText = fmt.Sprintf("INSERT INTO %s (%s) VALUES (%s)", table, strings.Join(cols, ", "), strings.Join(vals, ", "))
		if d.Kind == sql.KindInsert {
			sqlText += ret
			break
		}
		keyCols, err := idents(d.Key)
		if err != nil {
			return Statement{}, err
		}
		var updates []string
		for _, f := range d.Input {
			if slicesContains(d.Key, f.Column) {
				continue
			}
			q, err := ident(f.Column)
			if err != nil {
				return Statement{}, err
			}
			updates = append(updates, q+" = EXCLUDED."+q)
		}
		if len(updates) == 0 {
			return Statement{}, fmt.Errorf("driver: %s: upsert has no non-key input column", d.Name)
		}
		if stamp { // The declared key of a tenant table is unique within the tenant.
			keyCols = `"tenant_id", ` + keyCols
		}
		sqlText += fmt.Sprintf(" ON CONFLICT (%s) DO UPDATE SET %s%s", keyCols, strings.Join(updates, ", "), ret)
	case sql.KindGet:
		sel, err := selectList()
		if err != nil {
			return Statement{}, err
		}
		w, err := where(d.Key)
		if err != nil {
			return Statement{}, err
		}
		sqlText = fmt.Sprintf("SELECT %s FROM %s WHERE %s", sel, table, w)
	case sql.KindUpdate:
		var sets []string
		for _, c := range d.Columns {
			q, err := ident(c)
			if err != nil {
				return Statement{}, err
			}
			p, err := bind(c)
			if err != nil {
				return Statement{}, err
			}
			sets = append(sets, q+" = "+p)
		}
		w, err := where(d.Key)
		if err != nil {
			return Statement{}, err
		}
		ret, err := returning()
		if err != nil {
			return Statement{}, err
		}
		sqlText = fmt.Sprintf("UPDATE %s SET %s WHERE %s%s", table, strings.Join(sets, ", "), w, ret)
	case sql.KindGuardedUpdate:
		if d.Guard == nil {
			return Statement{}, fmt.Errorf("driver: %s: guarded update has no guard", d.Name)
		}
		col, err := ident(d.Guard.Column)
		if err != nil {
			return Statement{}, err
		}
		bound, err := ident(d.Guard.Bound)
		if err != nil {
			return Statement{}, err
		}
		amount, err := bind(d.Guard.Column)
		if err != nil {
			return Statement{}, err
		}
		w, err := where(d.Key)
		if err != nil {
			return Statement{}, err
		}
		ret, err := returning()
		if err != nil {
			return Statement{}, err
		}
		sqlText = fmt.Sprintf("UPDATE %s SET %s = %s + %s WHERE %s AND %s + %s <= %s%s",
			table, col, col, amount, w, col, amount, bound, ret)
	case sql.KindDelete:
		w, err := where(d.Key)
		if err != nil {
			return Statement{}, err
		}
		ret, err := returning()
		if err != nil {
			return Statement{}, err
		}
		sqlText = fmt.Sprintf("DELETE FROM %s WHERE %s%s", table, w, ret)
	case sql.KindList:
		sel, err := selectList()
		if err != nil {
			return Statement{}, err
		}
		w, err := filterWhere(d.Filters)
		if err != nil {
			return Statement{}, err
		}
		var order []string
		for _, o := range d.Order {
			q, err := ident(o.Column)
			if err != nil {
				return Statement{}, err
			}
			dir := " ASC"
			if o.Desc {
				dir = " DESC"
			}
			order = append(order, q+dir)
		}
		if len(order) == 0 {
			return Statement{}, fmt.Errorf("driver: %s: list has no order", d.Name)
		}
		if d.Limit <= 0 {
			return Statement{}, fmt.Errorf("driver: %s: list limit %d is not positive", d.Name, d.Limit)
		}
		sqlText = fmt.Sprintf("SELECT %s FROM %s", sel, table)
		if w != "" {
			sqlText += " WHERE " + w
		}
		sqlText += " ORDER BY " + strings.Join(order, ", ") + fmt.Sprintf(" LIMIT %d", d.Limit)
	case sql.KindCount:
		w, err := filterWhere(d.Filters)
		if err != nil {
			return Statement{}, err
		}
		sqlText = fmt.Sprintf("SELECT count(*) FROM %s", table)
		if w != "" {
			sqlText += " WHERE " + w
		}
	default:
		return Statement{}, fmt.Errorf("driver: %s: unknown operation kind %q", d.Name, d.Kind)
	}
	return Statement{SQL: sqlText, Params: params}, nil
}

func slicesContains(s []string, v string) bool {
	for _, x := range s {
		if x == v {
			return true
		}
	}
	return false
}
