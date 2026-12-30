package main

import (
	"context"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"log"
	"net"
	"net/http"
	"os"
	"strconv"
	"time"

	"github.com/vahan-sahakyan/fewparts/core"
)

// handler is a second way in, next to the command line. Both call the same core.
func handler(c core.Core, token string, ping func(context.Context) error) http.Handler {
	api := http.NewServeMux()
	api.HandleFunc("POST /notes", func(w http.ResponseWriter, r *http.Request) {
		var in struct {
			Text   string `json:"text"`
			Pinned bool   `json:"pinned"`
		}
		if !read(w, r, &in) {
			return
		}
		id, err := c.Save(r.Context(), in.Text, in.Pinned)
		write(w, map[string]int64{"id": id}, err)
	})
	api.HandleFunc("GET /notes", func(w http.ResponseWriter, r *http.Request) {
		notes, err := c.Find(r.Context(), r.FormValue("q"))
		write(w, list(notes), err)
	})
	api.HandleFunc("DELETE /notes/{id}", func(w http.ResponseWriter, r *http.Request) {
		id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
		if err != nil {
			err = core.ErrNotFound
		} else {
			err = c.Delete(r.Context(), id)
		}
		write(w, map[string]int64{"deleted": id}, err)
	})
	api.HandleFunc("POST /ask", func(w http.ResponseWriter, r *http.Request) {
		var in struct {
			Question string `json:"question"`
		}
		if !read(w, r, &in) {
			return
		}
		answer, err := c.Ask(r.Context(), in.Question)
		out := map[string]any{"answer": answer.Text, "notes": list(answer.Notes)}
		if answer.ModelErr != nil {
			out["model_error"] = answer.ModelErr.Error()
		}
		write(w, out, err)
	})

	all := http.NewServeMux()
	all.HandleFunc("GET /healthz", func(w http.ResponseWriter, r *http.Request) {
		write(w, map[string]bool{"ok": true}, ping(r.Context()))
	})
	want := []byte("Bearer " + token)
	all.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		if subtle.ConstantTimeCompare([]byte(r.Header.Get("Authorization")), want) != 1 {
			http.Error(w, "wrong or missing token", http.StatusUnauthorized)
			return
		}
		api.ServeHTTP(w, r)
	})
	return all
}

func list(notes []core.Note) []core.Note {
	if notes == nil {
		return []core.Note{} // [] in JSON, not null
	}
	return notes
}

func read(w http.ResponseWriter, r *http.Request, in any) bool {
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 64<<10)).Decode(in); err != nil {
		http.Error(w, "bad JSON: "+err.Error(), http.StatusBadRequest)
		return false
	}
	return true
}

func write(w http.ResponseWriter, out any, err error) {
	switch {
	case errors.Is(err, core.ErrEmpty), errors.Is(err, core.ErrTooLong):
		http.Error(w, err.Error(), http.StatusBadRequest)
	case errors.Is(err, core.ErrNotFound):
		http.Error(w, err.Error(), http.StatusNotFound)
	case err != nil:
		log.Print(err)
		http.Error(w, "something went wrong, see the log", http.StatusInternalServerError)
	default:
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(out)
	}
}

// serve runs until ctx ends, then lets open requests finish.
func serve(ctx context.Context, addr string, h http.Handler, slowest time.Duration) error {
	l, err := net.Listen("tcp", addr)
	if err != nil {
		return err
	}
	srv := &http.Server{Handler: h, ReadTimeout: 10 * time.Second, WriteTimeout: slowest + 10*time.Second}
	log.Print("listening on ", l.Addr())
	if err := ready(); err != nil {
		log.Print("could not tell systemd: ", err)
	}

	failed := make(chan error, 1)
	go func() { failed <- srv.Serve(l) }()
	select {
	case err := <-failed:
		return err
	case <-ctx.Done():
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	return srv.Shutdown(ctx)
}

// ready tells systemd that the program accepts requests. With Type=notify,
// "systemctl restart" then fails if a new version does not come up.
func ready() error {
	socket := os.Getenv("NOTIFY_SOCKET")
	if socket == "" {
		return nil // not started by systemd
	}
	conn, err := net.Dial("unixgram", socket)
	if err != nil {
		return err
	}
	defer conn.Close()
	_, err = conn.Write([]byte("READY=1"))
	return err
}
