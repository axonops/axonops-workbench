//go:build bdd

package bdd_test

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"

	"github.com/cucumber/godog"

	"github.com/axonops/axonops-workbench/go/internal/services/cqlai"
)

var _ cqlai.ObjectReader = (*cqlSession)(nil)

func (s *cqlSession) SchemaObjects(ctx context.Context) (cqlai.SchemaObjects, error) {
	s.c.mu.Lock()
	defer s.c.mu.Unlock()
	if s.c.objectsErr != nil {
		return cqlai.SchemaObjects{}, s.c.objectsErr
	}
	return s.c.objs, ctx.Err()
}

func (s *cqlSession) Roles(ctx context.Context) ([]cqlai.RoleMeta, error) {
	s.c.mu.Lock()
	defer s.c.mu.Unlock()
	if s.c.rolesErr != nil {
		return nil, s.c.rolesErr
	}
	return append([]cqlai.RoleMeta(nil), s.c.roles...), ctx.Err()
}

func (s *cqlSession) Topology(ctx context.Context) ([]cqlai.NodeMeta, error) {
	s.c.mu.Lock()
	defer s.c.mu.Unlock()
	return append([]cqlai.NodeMeta(nil), s.c.nodes...), ctx.Err()
}

// pairs splits "a:int,b:text" into names and types.
func pairs(s string) (names, types []string) {
	if s == "" {
		return nil, nil
	}
	for _, p := range strings.Split(s, ",") {
		n, t, _ := strings.Cut(p, ":")
		names, types = append(names, n), append(types, t)
	}
	return names, types
}

func (w *world) theKeyspaceHasViews(ks string, t *godog.Table) error {
	c := w.cqc()
	c.mu.Lock()
	defer c.mu.Unlock()
	for _, r := range t.Rows[1:] {
		c.objs.Views = append(c.objs.Views, cqlai.ViewMeta{Keyspace: ks, Name: r.Cells[0].Value, BaseTable: r.Cells[1].Value})
	}
	return nil
}

func (w *world) theKeyspaceHasIndexes(ks string, t *godog.Table) error {
	c := w.cqc()
	c.mu.Lock()
	defer c.mu.Unlock()
	for _, r := range t.Rows[1:] {
		c.objs.Indexes = append(c.objs.Indexes, cqlai.IndexMeta{Keyspace: ks, Name: r.Cells[0].Value, Table: r.Cells[1].Value, Kind: r.Cells[2].Value})
	}
	return nil
}

func (w *world) theKeyspaceHasTypes(ks string, t *godog.Table) error {
	c := w.cqc()
	c.mu.Lock()
	defer c.mu.Unlock()
	for _, r := range t.Rows[1:] {
		names, types := pairs(r.Cells[1].Value)
		c.objs.Types = append(c.objs.Types, cqlai.TypeMeta{Keyspace: ks, Name: r.Cells[0].Value, FieldNames: names, FieldTypes: types})
	}
	return nil
}

func (w *world) theKeyspaceHasFunctions(ks string, t *godog.Table) error {
	c := w.cqc()
	c.mu.Lock()
	defer c.mu.Unlock()
	for _, r := range t.Rows[1:] {
		names, types := pairs(r.Cells[3].Value)
		c.objs.Functions = append(c.objs.Functions, cqlai.FunctionMeta{
			Keyspace: ks, Name: r.Cells[0].Value, Language: r.Cells[1].Value, ReturnType: r.Cells[2].Value,
			ArgumentNames: names, ArgumentTypes: types, CalledOnNullInput: true,
		})
	}
	return nil
}

func (w *world) theKeyspaceHasAggregates(ks string, t *godog.Table) error {
	c := w.cqc()
	c.mu.Lock()
	defer c.mu.Unlock()
	for _, r := range t.Rows[1:] {
		c.objs.Aggregates = append(c.objs.Aggregates, cqlai.AggregateMeta{
			Keyspace: ks, Name: r.Cells[0].Value, StateFunc: r.Cells[1].Value, StateType: r.Cells[2].Value,
			ReturnType: r.Cells[3].Value, InitialCond: r.Cells[4].Value, ArgumentTypes: []string{r.Cells[2].Value},
		})
	}
	return nil
}

func (w *world) theClusterHasRoles(t *godog.Table) error {
	c := w.cqc()
	c.mu.Lock()
	defer c.mu.Unlock()
	for _, r := range t.Rows[1:] {
		c.roles = append(c.roles, cqlai.RoleMeta{Name: r.Cells[0].Value, Superuser: r.Cells[1].Value == "yes"})
	}
	return nil
}

func (w *world) theClusterHasNodes(t *godog.Table) error {
	c := w.cqc()
	c.mu.Lock()
	defer c.mu.Unlock()
	for _, r := range t.Rows[1:] {
		n := 1
		if len(r.Cells) > 2 {
			var err error
			if n, err = strconv.Atoi(r.Cells[2].Value); err != nil {
				return err
			}
		}
		for i := 0; i < n; i++ {
			c.nodes = append(c.nodes, cqlai.NodeMeta{Datacenter: r.Cells[0].Value, Rack: r.Cells[1].Value})
		}
	}
	return nil
}

func (w *world) theClusterRefusesToReadRoles() error {
	c := w.cqc()
	c.mu.Lock()
	defer c.mu.Unlock()
	c.rolesErr = errors.New("Unauthorized: User app has no SELECT permission on <table system_auth.roles>")
	return nil
}

func (w *world) theClusterFailsObjectReadsMentioning(text string) error {
	c := w.cqc()
	c.mu.Lock()
	defer c.mu.Unlock()
	c.objectsErr = fmt.Errorf("%s", text)
	return nil
}

func (w *world) theClusterHasManyTypes(n int, ks string) error {
	c := w.cqc()
	c.mu.Lock()
	defer c.mu.Unlock()
	for i := 0; i < n; i++ {
		c.objs.Types = append(c.objs.Types, cqlai.TypeMeta{Keyspace: ks, Name: fmt.Sprintf("t%05d", i)})
	}
	return nil
}

func registerCQLObjects(sc *godog.ScenarioContext, w *world) {
	sc.Step(`^the keyspace "([^"]*)" has these views:$`, w.theKeyspaceHasViews)
	sc.Step(`^the keyspace "([^"]*)" has these indexes:$`, w.theKeyspaceHasIndexes)
	sc.Step(`^the keyspace "([^"]*)" has these types:$`, w.theKeyspaceHasTypes)
	sc.Step(`^the keyspace "([^"]*)" has these functions:$`, w.theKeyspaceHasFunctions)
	sc.Step(`^the keyspace "([^"]*)" has these aggregates:$`, w.theKeyspaceHasAggregates)
	sc.Step(`^the cluster has these roles:$`, w.theClusterHasRoles)
	sc.Step(`^the cluster has these nodes:$`, w.theClusterHasNodes)
	sc.Step(`^the cluster refuses to read the roles$`, w.theClusterRefusesToReadRoles)
	sc.Step(`^the cluster fails object reads with an error mentioning "([^"]*)"$`, w.theClusterFailsObjectReadsMentioning)
	sc.Step(`^the cluster has (\d+) user types in the keyspace "([^"]*)"$`, w.theClusterHasManyTypes)
}
