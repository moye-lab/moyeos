// stage3 Part B test-only container probe. The exam LAN has no
// internet and the image ships no container image, so the test
// container is `docker import` of a tar holding ONLY this static
// binary (scratch-equivalent, labelled as such in the log). It is a
// real container on the real docker0 bridge; only its userland is
// minimal. CGO_ENABLED=0 so DNS goes through Go's resolver reading
// the /etc/resolv.conf Docker injected — exactly what we want to see.
//
//	/probe serve            HTTP :8080, body names the caller
//	/probe get <url>        GET, print status+body (egress evidence)
//	/probe resolve <name>   print resolv.conf + lookup result
//	/probe env              resolv.conf + interface addresses
package main

import (
	"context"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"time"
)

func main() {
	if len(os.Args) < 2 {
		fmt.Println("usage: probe serve|get <url>|resolve <name>|env")
		os.Exit(2)
	}
	switch os.Args[1] {
	case "serve":
		host, _ := os.Hostname()
		http.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
			fmt.Fprintf(w, "CTR-OK host=%s remote=%s path=%s\n", host, r.RemoteAddr, r.URL.Path)
		})
		fmt.Println("ctrprobe serving :8080 host=" + host)
		if err := http.ListenAndServe(":8080", nil); err != nil {
			fmt.Println("serve error:", err)
			os.Exit(1)
		}
	case "get":
		c := &http.Client{Timeout: 25 * time.Second}
		resp, err := c.Get(os.Args[2])
		if err != nil {
			fmt.Println("GET-ERROR:", err)
			os.Exit(1)
		}
		defer resp.Body.Close()
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
		fmt.Printf("GET status=%d body=%s", resp.StatusCode, body)
	case "resolve":
		showResolv()
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		addrs, err := net.DefaultResolver.LookupHost(ctx, os.Args[2])
		if err != nil {
			fmt.Println("RESOLVE-ERROR:", err)
			os.Exit(1)
		}
		fmt.Printf("RESOLVED %s -> %v\n", os.Args[2], addrs)
	case "env":
		showResolv()
		ifs, _ := net.Interfaces()
		for _, i := range ifs {
			addrs, _ := i.Addrs()
			fmt.Printf("iface %s %v\n", i.Name, addrs)
		}
	}
}

func showResolv() {
	b, err := os.ReadFile("/etc/resolv.conf")
	if err != nil {
		fmt.Println("resolv.conf unreadable:", err)
		return
	}
	fmt.Printf("--- /etc/resolv.conf ---\n%s--- end ---\n", b)
}
