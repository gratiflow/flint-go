// Loopback-only consumer built outside the Flint workspace.
package main

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"fmt"
	"net"
	"net/http"
	"os"
	"time"

	laravel "go.laravel.com"
	"go.laravel.com/config"
	"go.laravel.com/db"
	"go.laravel.com/db/sqlite"
	"go.laravel.com/schema"
	"go.laravel.com/web"

	"github.com/gratiflow/flint-go"
	"github.com/gratiflow/flint-go/crud"
	"github.com/gratiflow/flint-go/resource"
	"github.com/gratiflow/flint-go/resource/fields"
)

type Note struct {
	ID, Revision         int64
	Title, Body, Details string
}

type Comment struct{ Body string }

type Review struct{ Body, Source string }

func notes(key string) flint.Registration {
	options := []fields.Option{fields.Editable()}
	if os.Getenv("TOOLS") == "enabled" {
		options = append(options, fields.TextTool("dictation"))
	}
	title := fields.Text("title", "Title", append(options, fields.MaxLength(8, fields.StrictLimit))...)
	body := fields.Textarea("body", "Body", options...)
	comment := fields.ForAction(body)
	if os.Getenv("TOOLS") == "enabled" {
		comment = fields.ForAction(body, fields.TextTool("dictation"))
	}
	action := flint.FormAction[Note, Comment]("comment", "Comment").
		Authorize(func(context.Context, Note) error { return nil }).
		Fields(comment).Confirm("Add a comment?").Writes("body").
		Handle(func(_ context.Context, _ Note, input Comment) (map[string]any, error) {
			return map[string]any{"body": input.Body}, nil
		})
	actions := []flint.RecordAction[Note]{action}
	// The previous SDK predates actionFormState. Only the tool scenario needs a resolver.
	if key == "notes" && os.Getenv("REVIEW") == "enabled" {
		review := flint.FormAction[Note, Review]("review", "Review").
			Authorize(func(context.Context, Note) error { return nil }).
			Fields(comment, fields.Text("source", "Source")).Confirm("Review note?").
			ResolveForm(flint.ActionFormResolver[Note, Review]{
				Dependencies: []string{"body", "source"},
				Resolve: func(context.Context, flint.ActionFormInput[Note, Review]) (flint.ActionFormState, error) {
					return flint.ActionFormState{}, nil
				},
			}).
			Writes("body").Handle(func(_ context.Context, _ Note, input Review) (map[string]any, error) {
			return map[string]any{"body": input.Body}, nil
		})
		actions = append(actions, review)
	}
	return flint.Model(flint.Resource[Note]{
		Key: key, Title: key, Scope: crud.AllRows[Note], Concurrency: flint.Revision("revision"),
		Authorize: func(context.Context, resource.Operation, *Note) error { return nil },
		AuthorizeFields: func(context.Context) (resource.FieldPolicy, error) {
			if key == "restricted" {
				return resource.AllFields().Hide("details").ReadOnly("title"), nil
			}
			return resource.AllFields(), nil
		},
		Fields: []flint.Field{
			title, body, fields.Text("details", "Details", options...),
		},
		Presentation: resource.Presentation{Tabs: []resource.FormTab{
			{Key: "content", Title: "Content", Fields: []string{"title", "body"}},
			{Key: "details", Title: "More", Fields: []string{"details"}},
		}},
		Actions: actions,
	})
}

func main() {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		panic(err)
	}
	defer listener.Close()
	host := listener.Addr().String()
	key := make([]byte, 32)
	_, _ = rand.Read(key)
	panel := flint.New(flint.Config{
		BasePath: os.Getenv("PANEL"), Client: flint.Client(os.Getenv("CLIENT")), ClientFS: os.DirFS(os.Getenv("DIST")),
		ResolvePrincipal: func(*web.Request) (flint.Principal, bool, error) {
			return flint.Principal{Namespace: "test", Subject: "operator"}, true, nil
		},
		Authorize: func(context.Context, flint.Principal) error { return nil },
	}, flint.Shell(flint.CRUD(notes("notes"), notes("restricted")))...)
	app, err := laravel.New(laravel.Options{
		Env: config.NewEnv(map[string]string{
			"APP_ENV": "local", "APP_URL": "http://" + host,
			"APP_KEY":      "base64:" + base64.StdEncoding.EncodeToString(key),
			"DATABASE_URL": "sqlite::memory:", "SESSION_DRIVER": "memory", "LOG_CHANNEL": "stderr",
		}),
		Drivers: []db.Driver{sqlite.Driver}, Packages: []laravel.Package{panel},
	})
	if err != nil {
		panic(err)
	}
	defer app.Close()
	if err := schema.Create(app.Context(context.Background()), "notes", func(table *schema.Blueprint) {
		table.ID()
		table.BigInteger("revision").Default(1)
		table.String("title").Default("")
		table.Text("body").Default("")
		table.String("details").Default("")
	}); err != nil {
		panic(err)
	}
	mux := http.NewServeMux()
	mux.Handle("GET /static/speech/", http.StripPrefix("/static/speech/", http.FileServer(http.Dir("models"))))
	mux.HandleFunc("GET /sw.js", func(w http.ResponseWriter, r *http.Request) {
		http.ServeFile(w, r, "sw.js")
	})
	mux.Handle("/", app)
	server := http.Server{ReadHeaderTimeout: 5 * time.Second, Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Host != host {
			http.Error(w, "Forbidden", http.StatusForbidden)
			return
		}
		mux.ServeHTTP(w, r)
	})}
	fmt.Println("http://" + host)
	if err := server.Serve(listener); err != nil {
		panic(err)
	}
}
