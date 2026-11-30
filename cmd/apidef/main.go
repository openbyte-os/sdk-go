// Command apidef maintains an app's API definition file.
//
//	apidef stamp api.source.json api.json     date what changed in the source
//	apidef check api.previous.json api.json   confirm no frozen revision changed
//	apidef releases api.json                  list the releases the file resolves to
//	apidef openapi api.json [version]         print OpenAPI for a release, or latest
//	apidef test api.json                      run every operation's mapping tests
package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/openbyte-os/sdk-go/apidef"
)

func main() {
	if err := run(os.Args[1:], time.Now()); err != nil {
		fmt.Fprintln(os.Stderr, "apidef:", err)
		os.Exit(1)
	}
}

func run(args []string, now time.Time) error {
	if len(args) < 2 {
		return errors.New("usage: apidef stamp|check|releases|openapi|test <files>")
	}
	today := apidef.DateOf(now)
	switch command, files := args[0], args[1:]; {
	case command == "stamp" && len(files) == 2:
		src := &apidef.Source{}
		if err := read(files[0], src); err != nil {
			return err
		}
		doc := &apidef.Document{Format: apidef.Format}
		if err := read(files[1], doc); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
		previous := doc.Clone()
		changed, err := apidef.Stamp(src, doc, today)
		if err != nil {
			return err
		}
		if err := doc.Validate(); err != nil {
			return err
		}
		if problems := apidef.CheckFrozen(previous, doc, today); len(problems) > 0 {
			return errors.New(strings.Join(problems, "\n"))
		}
		ids := make([]string, 0, len(changed))
		for id := range changed {
			ids = append(ids, id)
		}
		slices.Sort(ids)
		for _, id := range ids {
			fmt.Printf("%-9s %s\n", changed[id].Level, id)
			for _, change := range changed[id].Changes {
				fmt.Printf("            %s %s\n", change.Path, change.Detail)
			}
		}
		raw, err := json.MarshalIndent(doc, "", "  ")
		if err != nil {
			return err
		}
		return os.WriteFile(files[1], append(raw, '\n'), 0o644)

	case command == "check" && len(files) == 2:
		previous, next := &apidef.Document{}, &apidef.Document{}
		if err := read(files[0], previous); err != nil {
			return err
		}
		if err := read(files[1], next); err != nil {
			return err
		}
		if err := next.Validate(); err != nil {
			return err
		}
		if problems := apidef.CheckFrozen(previous, next, today); len(problems) > 0 {
			return errors.New(strings.Join(problems, "\n"))
		}
		return nil

	case command == "test" && len(files) == 1:
		doc := &apidef.Document{}
		if err := read(files[0], doc); err != nil {
			return err
		}
		if err := doc.Validate(); err != nil {
			return err
		}
		failed := 0
		for _, id := range doc.OperationIDs() {
			op := doc.Operations[id]
			rev := op.Latest()
			if rev.Removed {
				continue
			}
			for _, problem := range rev.MappingProblems() {
				failed++
				fmt.Printf("FAIL  %s mapping: %s\n", id, problem)
			}
			if len(rev.Tests) == 0 {
				fmt.Printf("NONE  %s has no tests\n", id)
			}
			for _, result := range rev.RunTests(context.Background(), op, nil) {
				if result.Passed() {
					fmt.Printf("PASS  %s: %s\n", id, result.Name)
					continue
				}
				failed++
				fmt.Printf("FAIL  %s: %s\n", id, result.Name)
				for _, problem := range result.Problems {
					fmt.Printf("        %s\n", problem)
				}
			}
		}
		if failed > 0 {
			return fmt.Errorf("%d failed", failed)
		}
		return nil

	case (command == "releases" && len(files) == 1) || (command == "openapi" && (len(files) == 1 || len(files) == 2)):
		doc := &apidef.Document{}
		if err := read(files[0], doc); err != nil {
			return err
		}
		if err := doc.Validate(); err != nil {
			return err
		}
		plan := apidef.Resolve(doc, now, today)
		if command == "releases" {
			for _, release := range plan.Releases {
				fmt.Printf("%s  %d operations\n", release.Version, len(release.Operations))
			}
			fmt.Printf("%s   %d operations\n", apidef.Latest, len(doc.LatestRevisions()))
			return nil
		}
		version, operations := apidef.Latest, doc.LatestRevisions()
		if len(files) == 2 && files[1] != apidef.Latest {
			release := plan.Release(files[1])
			if release == nil {
				return fmt.Errorf("no release %s", files[1])
			}
			version, operations = release.Version, release.Operations
		}
		raw, err := apidef.OpenAPI("API", version, operations)
		if err != nil {
			return err
		}
		_, err = os.Stdout.Write(append(raw, '\n'))
		return err
	}
	return errors.New("usage: apidef stamp|check|releases|openapi|test <files>")
}

func read(path string, into any) error {
	raw, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	if err := json.Unmarshal(raw, into); err != nil {
		return fmt.Errorf("%s: %w", path, err)
	}
	return nil
}
