package main

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"

	"golang.org/x/term"

	"github.com/Retalak/improvearr/internal/config"
)

// hashPassword implements `improvearr hash-password`: it reads a password
// and prints a bcrypt hash of it for server.password_hash. On a terminal it
// asks for the password twice without echoing it; otherwise it reads the
// first line of stdin, so it can be piped in. The password is never taken as
// an argument, where it would end up in the shell history.
func hashPassword(stdin *os.File, stdout, stderr io.Writer) error {
	var p string
	if fd := int(stdin.Fd()); term.IsTerminal(fd) {
		read := func(prompt string) (string, error) {
			fmt.Fprint(stderr, prompt)
			b, err := term.ReadPassword(fd)
			fmt.Fprintln(stderr)
			return string(b), err
		}
		var err error
		if p, err = read("Password: "); err != nil {
			return err
		}
		again, err := read("Repeat password: ")
		if err != nil {
			return err
		}
		if again != p {
			return errors.New("the passwords don't match")
		}
	} else {
		line, err := bufio.NewReader(stdin).ReadString('\n')
		if err != nil && !errors.Is(err, io.EOF) {
			return err
		}
		p = strings.TrimRight(line, "\r\n")
	}
	h, err := config.HashPassword(p)
	if err != nil {
		return err
	}
	fmt.Fprintln(stdout, h)
	return nil
}
