package crypt

import "testing"

// Written in Ruby by the encryptor gem, like attr_encrypted does for users.encrypted_otp_secret.
func TestReadsGitLabOTPSecret(t *testing.T) {
	const key = "otp0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
	got, err := New(key).OpenSalted("1Cw7qDRvOPJ/O+7uItDauYT4reCwggU7aCaroYVUmXHlVTfC+iztlCjT/wwR\nx7Lr\n", "SOXC2Tszz/dK+iX/3BFPZg==\n", "_v+ENbVYMXAlkVsyQqYS11Q==\n")
	if err != nil || got != "JBSWY3DPEHPK3PXPJBSWY3DPEHPK3PXP" {
		t.Errorf("%q, %v", got, err)
	}
	if _, err := New("x"+key).OpenSalted("1Cw7qDRvOPJ/O+7uItDauYT4reCwggU7aCaroYVUmXHlVTfC+iztlCjT/wwR\nx7Lr\n", "SOXC2Tszz/dK+iX/3BFPZg==\n", "_v+ENbVYMXAlkVsyQqYS11Q==\n"); err == nil {
		t.Error("another key is accepted")
	}
}
