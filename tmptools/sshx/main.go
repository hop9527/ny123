// sshx runs one command on a remote host with password authentication.
// Diagnostics helper for this workstation only.
package main

import (
	"flag"
	"fmt"
	"net"
	"os"
	"strings"
	"time"

	"golang.org/x/crypto/ssh"
)

func main() {
	host := flag.String("host", "", "host:port or host")
	user := flag.String("user", "root", "user")
	pass := flag.String("pass", "", "password")
	timeout := flag.Duration("timeout", 30*time.Second, "dial and run timeout")
	script := flag.String("file", "", "local script piped to the remote command's stdin")
	flag.Parse()
	if *host == "" || *pass == "" {
		fmt.Fprintln(os.Stderr, "usage: sshx -host HOST -user USER -pass PASS [--] command")
		os.Exit(2)
	}
	command := strings.Join(flag.Args(), " ")
	if command == "" {
		if *script != "" {
			command = "bash -s"
		} else {
			command = "echo NO-COMMAND"
		}
	}
	var stdin *os.File
	if *script != "" {
		f, err := os.Open(*script)
		if err != nil {
			fmt.Fprintf(os.Stderr, "SSH-SCRIPT-ERROR: %v\n", err)
			os.Exit(1)
		}
		defer f.Close()
		stdin = f
	}
	addr := *host
	if _, _, err := net.SplitHostPort(addr); err != nil {
		addr = net.JoinHostPort(addr, "22")
	}
	keyboard := ssh.KeyboardInteractive(func(name, instruction string, questions []string, echos []bool) ([]string, error) {
		answers := make([]string, len(questions))
		for i := range answers {
			answers[i] = *pass
		}
		return answers, nil
	})
	cfg := &ssh.ClientConfig{
		User:            *user,
		Auth:            []ssh.AuthMethod{ssh.Password(*pass), keyboard},
		HostKeyCallback: ssh.InsecureIgnoreHostKey(),
		Timeout:         *timeout,
	}
	client, err := ssh.Dial("tcp", addr, cfg)
	if err != nil {
		fmt.Fprintf(os.Stderr, "SSH-DIAL-ERROR: %v\n", err)
		os.Exit(1)
	}
	defer client.Close()
	session, err := client.NewSession()
	if err != nil {
		fmt.Fprintf(os.Stderr, "SSH-SESSION-ERROR: %v\n", err)
		os.Exit(1)
	}
	defer session.Close()
	session.Stdout = os.Stdout
	session.Stderr = os.Stderr
	if stdin != nil {
		session.Stdin = stdin
	}
	done := make(chan error, 1)
	go func() { done <- session.Run(command) }()
	select {
	case err := <-done:
		if err != nil {
			fmt.Fprintf(os.Stderr, "\nSSH-RUN-EXIT: %v\n", err)
			os.Exit(1)
		}
	case <-time.After(*timeout):
		fmt.Fprintf(os.Stderr, "\nSSH-RUN-TIMEOUT after %s\n", *timeout)
		os.Exit(1)
	}
}
