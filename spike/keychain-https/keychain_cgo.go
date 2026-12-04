//go:build darwin && cgo

// Throwaway spike (task 01, S1). NOT production code, never merged into src/.
package main

/*
#cgo LDFLAGS: -framework Security -framework CoreFoundation
#include <Security/Security.h>
#include <CoreFoundation/CoreFoundation.h>
#include <stdlib.h>
#include <string.h>

// Selector codes shared with Go.
enum { ALG_ECDSA = 1, ALG_RSA_PSS = 2, ALG_RSA_PKCS1 = 3 };

static SecKeychainRef open_keychain(const char *path, OSStatus *st) {
	SecKeychainRef kc = NULL;
	*st = SecKeychainOpen(path, &kc);
	return kc;
}

// Lists ALL identities in one keychain (label queries proved unreliable, see S1 notes).
// Never prompts: auth UI is set to "fail". Caller releases the array.
static CFArrayRef list_identities(SecKeychainRef kc, OSStatus *st) {
	CFArrayRef search = CFArrayCreate(NULL, (const void **)&kc, 1, &kCFTypeArrayCallBacks);
	const void *keys[] = {kSecClass, kSecMatchSearchList, kSecReturnRef, kSecMatchLimit, kSecUseAuthenticationUI};
	const void *vals[] = {kSecClassIdentity, search, kCFBooleanTrue, kSecMatchLimitAll, kSecUseAuthenticationUIFail};
	CFDictionaryRef q = CFDictionaryCreate(NULL, keys, vals, 5, &kCFTypeDictionaryKeyCallBacks, &kCFTypeDictionaryValueCallBacks);
	CFTypeRef out = NULL;
	*st = SecItemCopyMatching(q, &out);
	CFRelease(q); CFRelease(search);
	return (CFArrayRef)out;
}

static SecIdentityRef identity_at(CFArrayRef a, long i) {
	return (SecIdentityRef)CFArrayGetValueAtIndex(a, i);
}

static OSStatus unlock_keychain(const char *path, const char *pw) {
	OSStatus st;
	SecKeychainRef kc = open_keychain(path, &st);
	if (st != errSecSuccess) return st;
	return SecKeychainUnlock(kc, (UInt32)strlen(pw), pw, TRUE);
}

static CFDataRef identity_cert_der(SecIdentityRef id, OSStatus *st) {
	SecCertificateRef cert = NULL;
	*st = SecIdentityCopyCertificate(id, &cert);
	if (*st != errSecSuccess) return NULL;
	CFDataRef d = SecCertificateCopyData(cert);
	CFRelease(cert);
	return d;
}

static SecKeyRef identity_key(SecIdentityRef id, OSStatus *st) {
	SecKeyRef k = NULL;
	*st = SecIdentityCopyPrivateKey(id, &k);
	return k;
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

// Signs a precomputed digest. Returns a malloc'd buffer (caller frees) or NULL with errmsg set.
static unsigned char *sign_digest(SecKeyRef key, int kind, int hashBits, const unsigned char *dig, int dlen, int *outlen, char *errmsg, int errcap) {
	SecKeyAlgorithm alg = pick_alg(kind, hashBits);
	if (!alg) { snprintf(errmsg, errcap, "unsupported algorithm kind=%d bits=%d", kind, hashBits); return NULL; }
	if (!SecKeyIsAlgorithmSupported(key, kSecKeyOperationTypeSign, alg)) {
		snprintf(errmsg, errcap, "key does not support algorithm kind=%d bits=%d", kind, hashBits); return NULL;
	}
	CFDataRef in = CFDataCreate(NULL, dig, dlen);
	CFErrorRef err = NULL;
	CFDataRef sig = SecKeyCreateSignature(key, alg, in, &err);
	CFRelease(in);
	if (!sig) {
		CFStringRef d = err ? CFErrorCopyDescription(err) : NULL;
		long code = err ? (long)CFErrorGetCode(err) : 0;
		char buf[400] = "unknown";
		if (d) { CFStringGetCString(d, buf, sizeof buf, kCFStringEncodingUTF8); CFRelease(d); }
		snprintf(errmsg, errcap, "SecKeyCreateSignature failed (code %ld): %s", code, buf);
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
*/
import "C"

import (
	"crypto"
	"crypto/rsa"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"io"
	"time"
	"unsafe"
)

func statusErr(what string, st C.OSStatus) error {
	var buf [256]C.char
	C.status_msg(st, &buf[0], C.int(len(buf)))
	return fmt.Errorf("%s: OSStatus %d (%s)", what, int(st), C.GoString(&buf[0]))
}

type keychainSigner struct {
	key  C.SecKeyRef
	pub  crypto.PublicKey
	isEC bool
}

func (s *keychainSigner) Public() crypto.PublicKey { return s.pub }

func (s *keychainSigner) Sign(_ io.Reader, digest []byte, opts crypto.SignerOpts) ([]byte, error) {
	var bits C.int
	switch opts.HashFunc() {
	case crypto.SHA256:
		bits = 256
	case crypto.SHA384:
		bits = 384
	case crypto.SHA512:
		bits = 512
	default:
		return nil, fmt.Errorf("unsupported hash %v", opts.HashFunc())
	}
	kind := C.int(C.ALG_RSA_PKCS1)
	if s.isEC {
		kind = C.ALG_ECDSA
	} else if _, ok := opts.(*rsa.PSSOptions); ok {
		kind = C.ALG_RSA_PSS
	}
	var outLen C.int
	var errBuf [512]C.char
	p := C.sign_digest(s.key, kind, bits, (*C.uchar)(unsafe.Pointer(&digest[0])), C.int(len(digest)), &outLen, &errBuf[0], C.int(len(errBuf)))
	if p == nil {
		return nil, errors.New(C.GoString(&errBuf[0]))
	}
	defer C.free(unsafe.Pointer(p))
	return C.GoBytes(unsafe.Pointer(p), outLen), nil
}

// loadIdentity picks, among identities whose certificate CN equals label, the valid one
// with the latest NotBefore (the renewal rule from plan section 3). The key stays in the Keychain.
func loadIdentity(keychainPath, label string) (*tls.Certificate, error) {
	cpath := C.CString(keychainPath)
	defer C.free(unsafe.Pointer(cpath))
	var st C.OSStatus
	kc := C.open_keychain(cpath, &st)
	if st != 0 || kc == 0 {
		return nil, statusErr("open keychain "+keychainPath, st)
	}
	arr := C.list_identities(kc, &st)
	if st != 0 || arr == 0 {
		return nil, statusErr("list identities", st)
	}
	defer C.CFRelease(C.CFTypeRef(arr))

	var best *x509.Certificate
	var bestDER []byte
	var bestID C.SecIdentityRef
	n := int(C.CFArrayGetCount(arr))
	now := time.Now()
	for i := 0; i < n; i++ {
		id := C.identity_at(arr, C.long(i))
		der := C.identity_cert_der(id, &st)
		if st != 0 || der == 0 {
			continue
		}
		b := C.GoBytes(unsafe.Pointer(C.CFDataGetBytePtr(der)), C.int(C.CFDataGetLength(der)))
		C.CFRelease(C.CFTypeRef(der))
		cert, err := x509.ParseCertificate(b)
		if err != nil || cert.Subject.CommonName != label || now.Before(cert.NotBefore) || now.After(cert.NotAfter) {
			continue
		}
		if best == nil || cert.NotBefore.After(best.NotBefore) {
			best, bestDER, bestID = cert, b, id
		}
	}
	if best == nil {
		return nil, fmt.Errorf("no valid identity with CN=%q among %d identities in %s", label, n, keychainPath)
	}
	key := C.identity_key(bestID, &st)
	if st != 0 || key == 0 {
		return nil, statusErr("copy private key (is the ACL missing?)", st)
	}
	_, isRSA := best.PublicKey.(*rsa.PublicKey)
	return &tls.Certificate{
		Certificate: [][]byte{bestDER},
		PrivateKey:  &keychainSigner{key: key, pub: best.PublicKey, isEC: !isRSA},
		Leaf:        best,
	}, nil
}

// unlockKeychain unlocks the keychain inside THIS process's security session (spike hypothesis test).
func unlockKeychain(keychainPath, password string) error {
	cp, cw := C.CString(keychainPath), C.CString(password)
	defer C.free(unsafe.Pointer(cp))
	defer C.free(unsafe.Pointer(cw))
	if st := C.unlock_keychain(cp, cw); st != 0 {
		return statusErr("unlock keychain", st)
	}
	return nil
}
