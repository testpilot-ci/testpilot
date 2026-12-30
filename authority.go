package main

import (
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	"encoding/pem"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"time"
)

// SERVICE_CA names a file of the authority that a git server of your own
// has its certificate from, as a company's server often has. One setting
// has every part check the server by it and by the public ones. Those are
// Testpilot itself for GitHub Enterprise Server, the service scripts, and on
// each machine the runner, git and what a job's actions run in. Nothing has
// its checking turned off.
//
// A machine is given the authority as the last word of its key's line,
// ca=CERTIFICATES, which every backend passes on as it is, so a backend of
// your own needs nothing new. The certificates are public.

// authorityMost is the most bytes that the file may hold. A Windows host
// passes the line on in a variable of its environment, which holds 32 KB at
// most. It is room for a company's chain, a root and three intermediates,
// with a few more roots of a bundle beside them, at about 2 KB each for a
// key of 4096 bits.
const authorityMost = 16 << 10

// errAuthorityBig is said as it is, where other faults of the file are said
// after its name.
var errAuthorityBig = fmt.Errorf("SERVICE_CA may hold %d KB at most", authorityMost>>10)

// An authority is what SERVICE_CA's file held.
type authority struct {
	word  string         // what a key's line ends with, ca= and each certificate
	certs *x509.CertPool // the system's own and these
}

// readAuthority reads the file. It holds certificates in PEM and nothing
// else, as a private key belongs in no setting of ours.
func readAuthority(path string) (*authority, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	text, err := io.ReadAll(io.LimitReader(f, authorityMost+1))
	if err != nil {
		return nil, err
	}
	if len(text) > authorityMost {
		return nil, errAuthorityBig
	}
	pool, err := x509.SystemCertPool()
	if err != nil {
		pool = x509.NewCertPool()
	}
	var each []string
	for rest := text; ; {
		var block *pem.Block
		if block, rest = pem.Decode(rest); block == nil {
			if len(strings.TrimSpace(string(rest))) > 0 {
				return nil, fmt.Errorf("it holds more than certificates in PEM, which begin with -----BEGIN CERTIFICATE-----")
			}
			break
		}
		if block.Type != "CERTIFICATE" {
			return nil, fmt.Errorf("it holds a %s, and only certificates belong in it", strings.ToLower(block.Type))
		}
		cert, err := x509.ParseCertificate(block.Bytes)
		if err != nil {
			return nil, fmt.Errorf("one of its certificates cannot be read (%v)", err)
		}
		if time.Now().After(cert.NotAfter) {
			return nil, fmt.Errorf("its certificate of %s ended on %s", cert.Subject.CommonName, cert.NotAfter.Format("2 January 2006"))
		}
		pool.AddCert(cert)
		each = append(each, base64.StdEncoding.EncodeToString(block.Bytes))
	}
	if len(each) == 0 {
		return nil, fmt.Errorf("it holds no certificate in PEM, which begins with -----BEGIN CERTIFICATE-----")
	}
	return &authority{word: " ca=" + strings.Join(each, ","), certs: pool}, nil
}

// client is an HTTP client that checks a server by the system's authorities
// and these.
func (a *authority) client(timeout time.Duration) *http.Client {
	t := http.DefaultTransport.(*http.Transport).Clone()
	t.TLSClientConfig = &tls.Config{RootCAs: a.certs, MinVersion: tls.VersionTLS12}
	return &http.Client{Timeout: timeout, Transport: t}
}
