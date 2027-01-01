package main

import (
	"context"
	"crypto/subtle"
	"encoding/json"
	"log"
	"net"
	"net/http"
	"os"
	"time"

	"github.com/vahan-sahakyan/fewparts/core"
)

// handler is the way in for other programs. Each can have conversations of its own.
func handler(a *core.Agent, token string, ping func(context.Context) error) http.Handler {
	api := http.NewServeMux()
	api.HandleFunc("POST /say", func(w http.ResponseWriter, r *http.Request) {
		var in struct {
			Text string `json:"text"`
			Talk string `json:"talk"` // any name for a conversation. Without one, there is one for all
			Key  string `json:"key"`  // send the same one again after a lost connection
		}
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 64<<10)).Decode(&in); err != nil {
			http.Error(w, "bad JSON: "+err.Error(), http.StatusBadRequest)
			return
		}
		if in.Key != "" {
			in.Key = "http:" + in.Key
		}
		reply, err := a.Reply(r.Context(), core.Input{Text: in.Text, At: time.Now(), Key: in.Key, Talk: "http/" + in.Talk})
		write(w, map[string]string{"reply": reply}, err)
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

func write(w http.ResponseWriter, out any, err error) {
	if err != nil {
		log.Print(err)
		http.Error(w, "something went wrong, see the log", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(out)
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
