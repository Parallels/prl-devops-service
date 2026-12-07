//go:build darwin && cgo

// Thin cgo layer over the Security framework (ported from the S1 spike,
// ../reference/keychain_cgo.go.txt). The spike's unlock and -pwfile paths
// were deliberately dropped (decision D9: the service never handles a
// keychain password; a locked keychain fails loudly per guide §9).
//
// Listing is always kSecMatchLimitAll + in-Go filtering: kSecAttrLabel
// queries returned the wrong certificate in S1, so the label never enters a
// SecItem query. The private key never leaves the keychain: handshakes sign
// through SecKeyCreateSignature, wrapped by the fail-fast timeoutSigner
// (kSecUseAuthenticationUIFail does NOT stop a consent dialog at sign time,
// S1 row 8 — the timeout is the guarantee that a failed sign is an error,
// never a hang).
package tlsprovider

/*
#cgo LDFLAGS: -framework Security -framework CoreFoundation -framework LocalAuthentication

#include <Security/Security.h>
#include <CoreFoundation/CoreFoundation.h>
#include <objc/runtime.h>
#include <objc/message.h>
#include <stdlib.h>
#include <string.h>
#include <stdio.h>

// The Security APIs we need are deprecated but functional; the deprecation
// noise is contained here and does not leak into the package build.
#pragma clang diagnostic push
#pragma clang diagnostic ignored "-Wdeprecated-declarations"

enum { ALG_ECDSA = 1, ALG_RSA_PSS = 2, ALG_RSA_PKCS1 = 3 };

// Newer SDKs changed how cgo types CF references (pointer vs integer), so Go
// never compares them to nil/0 directly: it asks C.
static int ref_is_null(CFTypeRef r) { return r == NULL; }

static SecKeychainRef open_keychain(const char *path, OSStatus *st) {
	SecKeychainRef kc = NULL;
	*st = SecKeychainOpen(path, &kc);
	if (*st != errSecSuccess) { return NULL; }
	return kc;
}

// An LAContext with interaction not allowed, attached to the listing query
// via kSecUseAuthenticationContext (belt to the timeout-braces: the dialog
// is suppressed where the framework honours it, and the Go-side timeout
// covers where it does not). Created via the ObjC runtime to avoid a
// hand-written .m file; nil when the framework/class is unavailable.
static void *make_la_context(void) {
	id cls = (id)objc_getClass("LAContext");
	if (!cls) { return NULL; }
	id (*newFn)(id, SEL) = (id (*)(id, SEL))objc_msgSend;
	id ctx = newFn(cls, sel_registerName("new"));
	if (!ctx) { return NULL; }
	// The LAContext property is interactionNotAllowed (macOS 10.13+); guard the
	// call so an SDK/runtime without it degrades to the Go-side timeout instead
	// of raising an uncaught NSException.
	SEL setter = sel_registerName("setInteractionNotAllowed:");
	BOOL (*respondsFn)(id, SEL, SEL) = (BOOL (*)(id, SEL, SEL))objc_msgSend;
	if (respondsFn(ctx, sel_registerName("respondsToSelector:"), setter)) {
		void (*setInteractionNotAllowed)(id, SEL, signed char) =
			(void (*)(id, SEL, signed char))objc_msgSend;
		setInteractionNotAllowed(ctx, setter, (signed char)1);
	}
	return ctx;
}

static void release_la_context(void *ctx) {
	if (!ctx) { return; }
	void (*releaseFn)(id, SEL) = (void (*)(id, SEL))objc_msgSend;
	releaseFn((id)ctx, sel_registerName("release"));
}

// Lists ALL identities in one keychain; never prompts on item access, the
// context says interactions are not allowed. Caller releases the array.
static CFArrayRef list_identities(SecKeychainRef kc, void *ctx, OSStatus *st) {
	CFArrayRef search = CFArrayCreate(NULL, (const void **)&kc, 1, &kCFTypeArrayCallBacks);
	const void *keys[] = {kSecClass, kSecMatchSearchList, kSecReturnRef,
	                      kSecMatchLimit, kSecUseAuthenticationUI, NULL};
	const void *vals[] = {kSecClassIdentity, search, kCFBooleanTrue,
	                      kSecMatchLimitAll, kSecUseAuthenticationUIFail, NULL};
	int count = 5;
	if (ctx) {
		keys[5] = kSecUseAuthenticationContext;
		vals[5] = (const void *)ctx;
		count = 6;
	}
	CFDictionaryRef q = CFDictionaryCreate(NULL, keys, vals, count,
	                                       &kCFTypeDictionaryKeyCallBacks,
	                                       &kCFTypeDictionaryValueCallBacks);
	CFTypeRef out = NULL;
	*st = SecItemCopyMatching(q, &out);
	CFRelease(q);
	CFRelease(search);
	return (CFArrayRef)out;
}

static SecIdentityRef identity_at(CFArrayRef a, long i) {
	return (SecIdentityRef)CFArrayGetValueAtIndex(a, i);
}

static CFDataRef identity_cert_der(SecIdentityRef id, OSStatus *st) {
	SecCertificateRef cert = NULL;
	*st = SecIdentityCopyCertificate(id, &cert);
	if (*st != errSecSuccess) { return NULL; }
	CFDataRef d = SecCertificateCopyData(cert);
	CFRelease(cert);
	return d;
}

static OSStatus identity_key(SecIdentityRef id, SecKeyRef *key) {
	return SecIdentityCopyPrivateKey(id, key);
}

static SecKeyAlgorithm pick_alg(int kind, int hashBits) {
	if (kind == ALG_ECDSA) {
		switch (hashBits) {
		case 256: return kSecKeyAlgorithmECDSASignatureDigestX962SHA256;
		case 384: return kSecKeyAlgorithmECDSASignatureDigestX962SHA384;
		case 512: return kSecKeyAlgorithmECDSASignatureDigestX962SHA512;
		}
	} else if (kind == ALG_RSA_PSS) {
		switch (hashBits) {
		case 256: return kSecKeyAlgorithmRSASignatureDigestPSSSHA256;
		case 384: return kSecKeyAlgorithmRSASignatureDigestPSSSHA384;
		case 512: return kSecKeyAlgorithmRSASignatureDigestPSSSHA512;
		}
	} else if (kind == ALG_RSA_PKCS1) {
		switch (hashBits) {
		case 256: return kSecKeyAlgorithmRSASignatureDigestPKCS1v15SHA256;
		case 384: return kSecKeyAlgorithmRSASignatureDigestPKCS1v15SHA384;
		case 512: return kSecKeyAlgorithmRSASignatureDigestPKCS1v15SHA512;
		}
	}
	return NULL;
}

// Signs a precomputed digest. Returns a malloc'd buffer (caller frees) or
// NULL with errmsg set.
static unsigned char *sign_digest(SecKeyRef key, int kind, int hashBits,
                                  const unsigned char *dig, int dlen,
                                  int *outlen, long *code, char *errmsg, int errcap) {
	*code = 0;
	SecKeyAlgorithm alg = pick_alg(kind, hashBits);
	if (!alg) { snprintf(errmsg, errcap, "unsupported algorithm kind=%d bits=%d", kind, hashBits); return NULL; }
	if (!SecKeyIsAlgorithmSupported(key, kSecKeyOperationTypeSign, alg)) {
		snprintf(errmsg, errcap, "key does not support algorithm kind=%d bits=%d", kind, hashBits);
		return NULL;
	}
	CFDataRef in = CFDataCreate(NULL, dig, dlen);
	CFErrorRef err = NULL;
	CFDataRef sig = SecKeyCreateSignature(key, alg, in, &err);
	CFRelease(in);
	if (!sig) {
		CFStringRef d = err ? CFErrorCopyDescription(err) : NULL;
		long ecode = err ? (long)CFErrorGetCode(err) : 0;
		*code = ecode;
		char buf[400] = "unknown";
		if (d) { CFStringGetCString(d, buf, sizeof buf, kCFStringEncodingUTF8); CFRelease(d); }
		snprintf(errmsg, errcap, "SecKeyCreateSignature failed (code %ld): %s", ecode, buf);
		if (err) CFRelease(err);
		return NULL;
	}
	*outlen = (int)CFDataGetLength(sig);
	unsigned char *out = malloc(*outlen);
	memcpy(out, CFDataGetBytePtr(sig), *outlen);
	CFRelease(sig);
	return out;
}

static void status_msg(OSStatus st, char *buf, int cap) {
	CFStringRef s = SecCopyErrorMessageString(st, NULL);
	buf[0] = 0;
	if (s) { CFStringGetCString(s, buf, cap, kCFStringEncodingUTF8); CFRelease(s); }
}

#pragma clang diagnostic pop
*/
import "C"

import (
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"io"
	"runtime"
	"time"
	"unsafe"

	"github.com/Parallels/prl-devops-service/basecontext"
)

// osStatusError maps a raw OSStatus through the guide §9 table.
func osStatusError(what string, st C.OSStatus) error {
	var buf [256]C.char
	C.status_msg(st, &buf[0], C.int(len(buf)))
	message := C.GoString(&buf[0])
	if message == "" {
		message = "no description"
	}

	return fmt.Errorf("%w (%s)", mapKeychainError(int(st), what), message)
}

// keychainSigner signs through a SecKeyRef: the private key never leaves
// the Keychain (plan: "the key stays in the Keychain").
type keychainSigner struct {
	key  C.SecKeyRef
	pub  crypto.PublicKey
	isEC bool
}

func (s *keychainSigner) Public() crypto.PublicKey { return s.pub }

func (s *keychainSigner) Sign(_ io.Reader, digest []byte, opts crypto.SignerOpts) ([]byte, error) {
	if s.key == 0 {
		return nil, errors.New("keychain key reference already released")
	}

	var bits C.int
	switch opts.HashFunc() {
	case crypto.SHA256:
		bits = 256
	case crypto.SHA384:
		bits = 384
	case crypto.SHA512:
		bits = 512
	default:
		return nil, fmt.Errorf("unsupported hash %v for keychain signing", opts.HashFunc())
	}

	kind := C.int(C.ALG_RSA_PKCS1)
	if s.isEC {
		kind = C.ALG_ECDSA
	} else if _, ok := opts.(*rsa.PSSOptions); ok {
		kind = C.ALG_RSA_PSS
	}

	var outLen C.int
	var osCode C.long
	var errBuf [512]C.char
	digestPtr := (*C.uchar)(unsafe.Pointer(&digest[0]))
	p := C.sign_digest(s.key, kind, bits, digestPtr, C.int(len(digest)),
		&outLen, &osCode, &errBuf[0], C.int(len(errBuf)))
	if p == nil {
		raw := C.GoString(&errBuf[0])
		if mapped := signStatusError(int(osCode)); mapped != nil {
			return nil, fmt.Errorf("%w [%s]", mapped, raw)
		}
		return nil, errors.New(raw)
	}
	defer C.free(unsafe.Pointer(p))

	return C.GoBytes(unsafe.Pointer(p), outLen), nil
}

// release frees the +1 reference SecIdentityCopyPrivateKey gave us. Only
// reachable through the finalizer, which never runs while a Sign holds the
// object.
func (s *keychainSigner) release() {
	if s.key != 0 {
		C.CFRelease(C.CFTypeRef(s.key))
		s.key = 0
	}
}

// KeychainProvider resolves the served certificate from a macOS keychain.
type KeychainProvider struct {
	path     ConfigValueFunc
	label    ConfigValueFunc
	sha1     ConfigValueFunc
	issuerCN ConfigValueFunc
}

func newKeychainProvider(cfg ProviderConfig) (CertificateProvider, error) {
	return &KeychainProvider{
		path:     cfg.KeychainPath,
		label:    cfg.KeychainLabel,
		sha1:     cfg.KeychainSHA1,
		issuerCN: cfg.KeychainIssuerCN,
	}, nil
}

func (p *KeychainProvider) Name() string { return SourceKeychain }

func (p *KeychainProvider) resolveFilter() KeychainFilter {
	filter := KeychainFilter{}
	if p.label != nil {
		filter.Label = p.label()
	}
	if p.sha1 != nil {
		filter.SHA1 = p.sha1()
	}
	if p.issuerCN != nil {
		filter.IssuerCN = p.issuerCN()
	}

	return filter
}

func (p *KeychainProvider) keychainPath() string {
	if p.path != nil {
		if path := p.path(); path != "" {
			return path
		}
	}

	return DefaultKeychainPath
}

// Load lists every identity, applies the filter in Go, and signs through
// the selected SecKeyRef. Every Load re-lists, so a renewal imported under
// the same CN is picked up by the next poll (plan Q7).
func (p *KeychainProvider) Load(ctx basecontext.ApiContext) (*tls.Certificate, CertInfo, error) {
	_ = ctx

	// Validate the selector before touching the keychain: an empty filter must never serve a
	// certificate, and the reason must not depend on what the keychain contains.
	if p.resolveFilter().isEmpty() {
		return nil, CertInfo{}, errEmptyKeychainFilter()
	}

	path := p.keychainPath()
	cpath := C.CString(path)
	defer C.free(unsafe.Pointer(cpath))

	var st C.OSStatus
	kc := C.open_keychain(cpath, &st)
	if C.ref_is_null(C.CFTypeRef(kc)) != 0 || st != 0 {
		return nil, CertInfo{}, osStatusError("open keychain "+path, st)
	}
	defer C.CFRelease(C.CFTypeRef(kc))

	lactx := C.make_la_context()
	if lactx != nil {
		defer C.release_la_context(lactx)
	}

	arr := C.list_identities(kc, lactx, &st)
	if C.ref_is_null(C.CFTypeRef(arr)) != 0 || st != 0 {
		if C.ref_is_null(C.CFTypeRef(arr)) == 0 {
			C.CFRelease(C.CFTypeRef(arr))
		}
		return nil, CertInfo{}, osStatusError("list identities in "+path, st)
	}
	defer C.CFRelease(C.CFTypeRef(arr))

	candidates, identities := collectCandidates(arr)

	selected, err := selectIdentity(candidates, p.resolveFilter(), time.Now())
	if err != nil {
		return nil, CertInfo{}, fmt.Errorf("%w", err)
	}

	index := indexOfSHA1(candidates, selected.SHA1Hex)
	if index < 0 {
		return nil, CertInfo{}, fmt.Errorf("selected identity %s disappeared from the keychain", selected.SHA1Hex)
	}

	var key C.SecKeyRef
	if st := C.identity_key(identities[index], &key); st != 0 || key == 0 {
		return nil, CertInfo{}, osStatusError(
			fmt.Sprintf("copy private key for %s (is the ACL missing? prldevops tls trust)", selected.SHA1Hex), st)
	}

	signer := &keychainSigner{key: key, pub: selected.Leaf.PublicKey, isEC: !isRSAKey(selected.Leaf)}
	runtime.SetFinalizer(signer, (*keychainSigner).release)

	certificate := &tls.Certificate{
		Certificate: [][]byte{selected.DER},
		PrivateKey:  newTimeoutSigner(signer, defaultKeychainSignTimeout),
		Leaf:        selected.Leaf,
	}

	info, err := certInfoFromCertificate(certificate, SourceKeychain)
	if err != nil {
		signer.release()
		return nil, CertInfo{}, err
	}

	return certificate, info, nil
}

// collectCandidates borrows the DER of every listed identity; key material
// is not touched (selection must not depend on ACL success).
func collectCandidates(arr C.CFArrayRef) ([]identityCandidate, []C.SecIdentityRef) {
	count := int(C.CFArrayGetCount(arr))
	candidates := make([]identityCandidate, 0, count)
	identities := make([]C.SecIdentityRef, 0, count)

	for i := 0; i < count; i++ {
		id := C.identity_at(arr, C.long(i))
		var st C.OSStatus
		der := C.identity_cert_der(id, &st)
		if st != 0 || C.ref_is_null(C.CFTypeRef(der)) != 0 {
			continue
		}
		bytes := C.GoBytes(unsafe.Pointer(C.CFDataGetBytePtr(der)), C.int(C.CFDataGetLength(der)))
		C.CFRelease(C.CFTypeRef(der))

		candidates = append(candidates, identityCandidate{DER: bytes})
		identities = append(identities, id)
	}

	return candidates, identities
}

func indexOfSHA1(candidates []identityCandidate, want string) int {
	for i := range candidates {
		if leafSHA1Hex(candidates[i].DER) == want {
			return i
		}
	}

	return -1
}

func isRSAKey(leaf *x509.Certificate) bool {
	_, ok := leaf.PublicKey.(*rsa.PublicKey)
	return ok
}

// inspectKeychain lists identities without touching any private key
// (prldevops tls inspect).
func inspectKeychain(keychainPath string) ([]KeychainIdentityInfo, error) {
	if keychainPath == "" {
		keychainPath = DefaultKeychainPath
	}

	cpath := C.CString(keychainPath)
	defer C.free(unsafe.Pointer(cpath))

	var st C.OSStatus
	kc := C.open_keychain(cpath, &st)
	if C.ref_is_null(C.CFTypeRef(kc)) != 0 || st != 0 {
		return nil, osStatusError("open keychain "+keychainPath, st)
	}
	defer C.CFRelease(C.CFTypeRef(kc))

	lactx := C.make_la_context()
	if lactx != nil {
		defer C.release_la_context(lactx)
	}

	arr := C.list_identities(kc, lactx, &st)
	if C.ref_is_null(C.CFTypeRef(arr)) != 0 || st != 0 {
		if C.ref_is_null(C.CFTypeRef(arr)) == 0 {
			C.CFRelease(C.CFTypeRef(arr))
		}
		return nil, osStatusError("list identities in "+keychainPath, st)
	}
	defer C.CFRelease(C.CFTypeRef(arr))

	candidates, _ := collectCandidates(arr)

	infos := make([]KeychainIdentityInfo, 0, len(candidates))
	for _, candidate := range candidates {
		leaf, err := x509.ParseCertificate(candidate.DER)
		if err != nil {
			continue
		}
		infos = append(infos, KeychainIdentityInfo{
			SHA1:       leafSHA1Hex(candidate.DER),
			CommonName: leaf.Subject.CommonName,
			IssuerCN:   leaf.Issuer.CommonName,
			NotBefore:  leaf.NotBefore,
			NotAfter:   leaf.NotAfter,
			Keychain:   keychainPath,
		})
	}

	return infos, nil
}

// testSignKeychain loads the identity and performs one random-digest sign
// without any server: the exact operation a handshake needs, so operators
// can prove the ACL works outside the service (prldevops tls inspect).
func testSignKeychain(keychainPath string, filter KeychainFilter) error {
	provider := &KeychainProvider{
		path:     staticString(keychainPath),
		label:    staticString(filter.Label),
		sha1:     staticString(filter.SHA1),
		issuerCN: staticString(filter.IssuerCN),
	}

	certificate, _, err := provider.Load(basecontext.NewBaseContext())
	if err != nil {
		return err
	}

	signer, ok := certificate.PrivateKey.(*timeoutSigner)
	if !ok {
		return errors.New("unexpected signer implementation")
	}

	digest := make([]byte, 32)
	if _, err := rand.Read(digest); err != nil {
		return err
	}

	if _, err := signer.Sign(rand.Reader, digest, crypto.SHA256); err != nil {
		return fmt.Errorf("test sign failed (the handshake would fail the same way): %w", err)
	}

	return nil
}

func staticString(value string) ConfigValueFunc {
	return func() string { return value }
}
