package sshagent

import (
	"bytes"
	"crypto"
	"crypto/ecdsa"
	"crypto/ed25519"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha1"
	"crypto/sha256"
	"crypto/sha512"
	"crypto/x509"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"math/big"
	"strings"
)

const (
	FlagRSASHA256 uint32 = 2 // SSH_AGENT_RSA_SHA2_256
	FlagRSASHA512 uint32 = 4 // SSH_AGENT_RSA_SHA2_512
)

// PublicKeyEntry represents an SSH public key wire blob and human-readable comment/title.
type PublicKeyEntry struct {
	Blob    []byte
	Comment string
	ItemID  string
}

type opItemSSHJSON struct {
	ID       string `json:"id"`
	Title    string `json:"title"`
	Category string `json:"category"`
	Fields   []struct {
		ID    string `json:"id"`
		Label string `json:"label"`
		Type  string `json:"type"`
		Value string `json:"value"`
	} `json:"fields"`
}

// ExtractPublicKeyFromOpJSON extracts the OpenSSH public key wire blob and title
// from a 1Password `op item get --format json` payload for an SSH_KEY item.
// It never retains private key bytes.
func ExtractPublicKeyFromOpJSON(itemJSON []byte) (PublicKeyEntry, bool) {
	var item opItemSSHJSON
	if err := json.Unmarshal(itemJSON, &item); err != nil {
		return PublicKeyEntry{}, false
	}
	cat := strings.ToUpper(strings.ReplaceAll(strings.TrimSpace(item.Category), " ", "_"))
	if cat != "SSH_KEY" {
		return PublicKeyEntry{}, false
	}

	var pubLine, privPEM string
	for _, f := range item.Fields {
		id := strings.ToLower(strings.TrimSpace(f.ID))
		lbl := strings.ToLower(strings.TrimSpace(f.Label))
		if id == "public_key" || lbl == "public key" {
			pubLine = strings.TrimSpace(f.Value)
		} else if id == "private_key" || lbl == "private key" || strings.EqualFold(strings.TrimSpace(f.Type), "SSHKEY") {
			privPEM = strings.TrimSpace(f.Value)
		}
	}

	comment := strings.TrimSpace(item.Title)
	if pubLine != "" {
		if blob, parsedComment, err := ParseAuthorizedKey(pubLine); err == nil {
			if comment == "" {
				comment = parsedComment
			}
			return PublicKeyEntry{Blob: blob, Comment: comment, ItemID: item.ID}, true
		}
	}
	if privPEM != "" {
		if priv, err := ParsePrivateKeyPEM([]byte(privPEM)); err == nil {
			defer ZeroPrivateKey(priv)
			if blob, err := PublicKeyBlobFromPrivate(priv); err == nil {
				return PublicKeyEntry{Blob: blob, Comment: comment, ItemID: item.ID}, true
			}
		}
	}
	return PublicKeyEntry{}, false
}

// ExtractPrivateKeyFromOpJSON extracts and parses the private key from a 1Password SSH_KEY JSON payload.
// Callers MUST call ZeroPrivateKey(priv) as soon as signing completes.
func ExtractPrivateKeyFromOpJSON(itemJSON []byte) (crypto.Signer, string, error) {
	var item opItemSSHJSON
	if err := json.Unmarshal(itemJSON, &item); err != nil {
		return nil, "", err
	}
	var privPEM string
	for _, f := range item.Fields {
		id := strings.ToLower(strings.TrimSpace(f.ID))
		lbl := strings.ToLower(strings.TrimSpace(f.Label))
		if id == "private_key" || lbl == "private key" || strings.EqualFold(strings.TrimSpace(f.Type), "SSHKEY") {
			privPEM = strings.TrimSpace(f.Value)
			break
		}
	}
	if privPEM == "" {
		return nil, item.Title, errors.New("ssh item has no private_key field")
	}
	pemBytes := []byte(privPEM)
	defer zeroSlice(pemBytes)
	signer, err := ParsePrivateKeyPEM(pemBytes)
	if err != nil {
		return nil, item.Title, err
	}
	return signer, item.Title, nil
}

// ParseAuthorizedKey parses an OpenSSH public key line ("ssh-ed25519 AAAA... comment")
// into its raw SSH wire public key blob and comment.
func ParseAuthorizedKey(line string) ([]byte, string, error) {
	fields := strings.Fields(strings.TrimSpace(line))
	if len(fields) < 2 {
		return nil, "", errors.New("invalid authorized_key format")
	}
	blob, err := base64.StdEncoding.DecodeString(fields[1])
	if err != nil {
		return nil, "", fmt.Errorf("decode public key base64: %w", err)
	}
	keyType, _, err := readSSHString(blob)
	if err != nil || string(keyType) != fields[0] {
		return nil, "", errors.New("public key wire type mismatch")
	}
	comment := ""
	if len(fields) >= 3 {
		comment = strings.Join(fields[2:], " ")
	}
	return blob, comment, nil
}

// ParsePrivateKeyPEM parses PKCS#8, PKCS#1 RSA, SEC1 EC, or unencrypted OpenSSH private keys.
func ParsePrivateKeyPEM(pemBytes []byte) (crypto.Signer, error) {
	block, _ := pem.Decode(pemBytes)
	if block == nil {
		return nil, errors.New("no PEM block found")
	}
	defer zeroSlice(block.Bytes)

	switch block.Type {
	case "PRIVATE KEY":
		k, err := x509.ParsePKCS8PrivateKey(block.Bytes)
		if err != nil {
			return nil, fmt.Errorf("parse pkcs8: %w", err)
		}
		signer, ok := k.(crypto.Signer)
		if !ok {
			return nil, fmt.Errorf("unsupported pkcs8 key type %T", k)
		}
		return signer, nil

	case "RSA PRIVATE KEY":
		return x509.ParsePKCS1PrivateKey(block.Bytes)

	case "EC PRIVATE KEY":
		return x509.ParseECPrivateKey(block.Bytes)

	case "OPENSSH PRIVATE KEY":
		return parseOpenSSHPrivateKey(block.Bytes)

	default:
		return nil, fmt.Errorf("unsupported PEM key type %q", block.Type)
	}
}

func parseOpenSSHPrivateKey(raw []byte) (crypto.Signer, error) {
	const magic = "openssh-key-v1\x00"
	if !bytes.HasPrefix(raw, []byte(magic)) {
		return nil, errors.New("invalid openssh private key magic")
	}
	rest := raw[len(magic):]

	cipherName, rest, err := readSSHString(rest)
	if err != nil {
		return nil, err
	}
	kdfName, rest, err := readSSHString(rest)
	if err != nil {
		return nil, err
	}
	_, rest, err = readSSHString(rest) // kdfOptions
	if err != nil {
		return nil, err
	}
	if string(cipherName) != "none" || string(kdfName) != "none" {
		return nil, errors.New("encrypted openssh private keys are not supported")
	}
	if len(rest) < 4 {
		return nil, errors.New("truncated openssh key count")
	}
	numKeys := binary.BigEndian.Uint32(rest[:4])
	rest = rest[4:]
	if numKeys < 1 {
		return nil, errors.New("openssh key contains 0 keys")
	}
	// Skip public key blobs
	for i := uint32(0); i < numKeys; i++ {
		_, rest, err = readSSHString(rest)
		if err != nil {
			return nil, err
		}
	}
	privBlob, _, err := readSSHString(rest)
	if err != nil {
		return nil, err
	}
	if len(privBlob) < 8 {
		return nil, errors.New("truncated openssh private section")
	}
	check1 := binary.BigEndian.Uint32(privBlob[0:4])
	check2 := binary.BigEndian.Uint32(privBlob[4:8])
	if check1 != check2 {
		return nil, errors.New("openssh private key checksum mismatch")
	}
	cur := privBlob[8:]
	keyTypeBytes, cur, err := readSSHString(cur)
	if err != nil {
		return nil, err
	}
	keyType := string(keyTypeBytes)

	switch keyType {
	case "ssh-ed25519":
		_, cur, err = readSSHString(cur) // 32-byte pub
		if err != nil {
			return nil, err
		}
		privBytes, _, err := readSSHString(cur)
		if err != nil {
			return nil, err
		}
		if len(privBytes) != ed25519.PrivateKeySize {
			return nil, fmt.Errorf("unexpected ed25519 private key length %d", len(privBytes))
		}
		out := make(ed25519.PrivateKey, ed25519.PrivateKeySize)
		copy(out, privBytes)
		return out, nil

	case "ssh-rsa":
		nBytes, cur, err := readSSHString(cur)
		if err != nil {
			return nil, err
		}
		eBytes, cur, err := readSSHString(cur)
		if err != nil {
			return nil, err
		}
		dBytes, cur, err := readSSHString(cur)
		if err != nil {
			return nil, err
		}
		_, cur, err = readSSHString(cur) // iqmp
		if err != nil {
			return nil, err
		}
		pBytes, cur, err := readSSHString(cur)
		if err != nil {
			return nil, err
		}
		qBytes, _, err := readSSHString(cur)
		if err != nil {
			return nil, err
		}
		n := new(big.Int).SetBytes(nBytes)
		e := int(new(big.Int).SetBytes(eBytes).Int64())
		d := new(big.Int).SetBytes(dBytes)
		p := new(big.Int).SetBytes(pBytes)
		q := new(big.Int).SetBytes(qBytes)
		key := &rsa.PrivateKey{
			PublicKey: rsa.PublicKey{N: n, E: e},
			D:         d,
			Primes:    []*big.Int{p, q},
		}
		key.Precompute()
		if err := key.Validate(); err != nil {
			return nil, err
		}
		return key, nil

	case "ecdsa-sha2-nistp256", "ecdsa-sha2-nistp384", "ecdsa-sha2-nistp521":
		curveNameBytes, cur, err := readSSHString(cur)
		if err != nil {
			return nil, err
		}
		pubPoint, cur, err := readSSHString(cur)
		if err != nil {
			return nil, err
		}
		dBytes, _, err := readSSHString(cur)
		if err != nil {
			return nil, err
		}
		curve, err := ecdsaCurveByName(string(curveNameBytes))
		if err != nil {
			return nil, err
		}
		byteLen := (curve.Params().BitSize + 7) / 8
		if len(pubPoint) != 1+2*byteLen || pubPoint[0] != 0x04 {
			return nil, errors.New("invalid ecdsa uncompressed public point")
		}
		x := new(big.Int).SetBytes(pubPoint[1 : 1+byteLen])
		y := new(big.Int).SetBytes(pubPoint[1+byteLen:])
		d := new(big.Int).SetBytes(dBytes)
		return &ecdsa.PrivateKey{
			PublicKey: ecdsa.PublicKey{Curve: curve, X: x, Y: y},
			D:         d,
		}, nil

	default:
		return nil, fmt.Errorf("unsupported openssh key type %q", keyType)
	}
}

func ecdsaCurveByName(name string) (elliptic.Curve, error) {
	switch name {
	case "nistp256":
		return elliptic.P256(), nil
	case "nistp384":
		return elliptic.P384(), nil
	case "nistp521":
		return elliptic.P521(), nil
	default:
		return nil, fmt.Errorf("unsupported ecdsa curve %q", name)
	}
}

func ecdsaCurveName(c elliptic.Curve) (string, error) {
	switch c {
	case elliptic.P256():
		return "nistp256", nil
	case elliptic.P384():
		return "nistp384", nil
	case elliptic.P521():
		return "nistp521", nil
	default:
		return "", errors.New("unsupported ecdsa curve")
	}
}

// PublicKeyBlobFromPrivate derives the canonical OpenSSH wire public key blob from a crypto.Signer.
func PublicKeyBlobFromPrivate(signer crypto.Signer) ([]byte, error) {
	switch pub := signer.Public().(type) {
	case ed25519.PublicKey:
		var buf bytes.Buffer
		writeSSHString(&buf, []byte("ssh-ed25519"))
		writeSSHString(&buf, pub)
		return buf.Bytes(), nil

	case *rsa.PublicKey:
		var buf bytes.Buffer
		writeSSHString(&buf, []byte("ssh-rsa"))
		writeSSHMPInt(&buf, big.NewInt(int64(pub.E)))
		writeSSHMPInt(&buf, pub.N)
		return buf.Bytes(), nil

	case *ecdsa.PublicKey:
		curveName, err := ecdsaCurveName(pub.Curve)
		if err != nil {
			return nil, err
		}
		byteLen := (pub.Curve.Params().BitSize + 7) / 8
		point := make([]byte, 1+2*byteLen)
		point[0] = 0x04
		pub.X.FillBytes(point[1 : 1+byteLen])
		pub.Y.FillBytes(point[1+byteLen:])
		var buf bytes.Buffer
		writeSSHString(&buf, []byte("ecdsa-sha2-"+curveName))
		writeSSHString(&buf, []byte(curveName))
		writeSSHString(&buf, point)
		return buf.Bytes(), nil

	default:
		return nil, fmt.Errorf("unsupported public key type %T", pub)
	}
}

// Sign produces an RFC-compliant SSH signature blob for SSH_AGENTC_SIGN_REQUEST.
func Sign(signer crypto.Signer, data []byte, flags uint32) ([]byte, error) {
	switch k := signer.(type) {
	case ed25519.PrivateKey:
		sig := ed25519.Sign(k, data)
		var buf bytes.Buffer
		writeSSHString(&buf, []byte("ssh-ed25519"))
		writeSSHString(&buf, sig)
		return buf.Bytes(), nil

	case *rsa.PrivateKey:
		var algo string
		var hashFunc crypto.Hash
		var digest []byte
		switch {
		case flags&FlagRSASHA512 != 0:
			algo = "rsa-sha2-512"
			hashFunc = crypto.SHA512
			sum := sha512.Sum512(data)
			digest = sum[:]
		case flags&FlagRSASHA256 != 0:
			algo = "rsa-sha2-256"
			hashFunc = crypto.SHA256
			sum := sha256.Sum256(data)
			digest = sum[:]
		default:
			algo = "ssh-rsa"
			hashFunc = crypto.SHA1
			sum := sha1.Sum(data)
			digest = sum[:]
		}
		sig, err := rsa.SignPKCS1v15(rand.Reader, k, hashFunc, digest)
		if err != nil {
			return nil, err
		}
		var buf bytes.Buffer
		writeSSHString(&buf, []byte(algo))
		writeSSHString(&buf, sig)
		return buf.Bytes(), nil

	case *ecdsa.PrivateKey:
		curveName, err := ecdsaCurveName(k.Curve)
		if err != nil {
			return nil, err
		}
		var digest []byte
		switch k.Curve {
		case elliptic.P256():
			sum := sha256.Sum256(data)
			digest = sum[:]
		case elliptic.P384():
			sum := sha512.Sum384(data)
			digest = sum[:]
		case elliptic.P521():
			sum := sha512.Sum512(data)
			digest = sum[:]
		default:
			return nil, errors.New("unsupported ecdsa curve")
		}
		r, s, err := ecdsa.Sign(rand.Reader, k, digest)
		if err != nil {
			return nil, err
		}
		var sigInner bytes.Buffer
		writeSSHMPInt(&sigInner, r)
		writeSSHMPInt(&sigInner, s)
		var buf bytes.Buffer
		writeSSHString(&buf, []byte("ecdsa-sha2-"+curveName))
		writeSSHString(&buf, sigInner.Bytes())
		return buf.Bytes(), nil

	default:
		return nil, fmt.Errorf("unsupported signer type %T", signer)
	}
}

// ZeroPrivateKey overwrites secret key material in RAM immediately after use.
func ZeroPrivateKey(signer crypto.Signer) {
	switch k := signer.(type) {
	case ed25519.PrivateKey:
		zeroSlice(k)
	case *rsa.PrivateKey:
		if k == nil {
			return
		}
		zeroBigInt(k.D)
		for _, p := range k.Primes {
			zeroBigInt(p)
		}
		zeroBigInt(k.Precomputed.Dp)
		zeroBigInt(k.Precomputed.Dq)
		zeroBigInt(k.Precomputed.Qinv)
	case *ecdsa.PrivateKey:
		if k == nil {
			return
		}
		zeroBigInt(k.D)
	}
}

func zeroBigInt(n *big.Int) {
	if n == nil {
		return
	}
	words := n.Bits()
	for i := range words {
		words[i] = 0
	}
}

func zeroSlice(b []byte) {
	for i := range b {
		b[i] = 0
	}
}

func readSSHString(b []byte) ([]byte, []byte, error) {
	if len(b) < 4 {
		return nil, nil, errors.New("truncated ssh string length")
	}
	n := binary.BigEndian.Uint32(b[:4])
	if uint64(len(b)-4) < uint64(n) {
		return nil, nil, errors.New("truncated ssh string payload")
	}
	return b[4 : 4+n], b[4+n:], nil
}

func writeSSHString(buf *bytes.Buffer, data []byte) {
	var lenBuf [4]byte
	binary.BigEndian.PutUint32(lenBuf[:], uint32(len(data)))
	buf.Write(lenBuf[:])
	buf.Write(data)
}

func writeSSHMPInt(buf *bytes.Buffer, n *big.Int) {
	if n == nil || n.Sign() == 0 {
		writeSSHString(buf, nil)
		return
	}
	b := n.Bytes()
	if len(b) > 0 && b[0]&0x80 != 0 {
		padded := make([]byte, len(b)+1)
		copy(padded[1:], b)
		writeSSHString(buf, padded)
		return
	}
	writeSSHString(buf, b)
}
