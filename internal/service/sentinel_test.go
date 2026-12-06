package service

import (
	"strings"
	"testing"
)

func TestSentinelFNV(t *testing.T) {
	generator := newSentinelGenerator("device", "")
	if got := generator.fnv1a32("hello"); got != "888d766e" {
		t.Fatalf("fnv1a32(hello) = %s, want 888d766e", got)
	}
	if got := generator.fnv1a32(""); got != "ab3e7c0b" {
		t.Fatalf("fnv1a32(empty) = %s, want ab3e7c0b", got)
	}
}

func TestSentinelTokenShapes(t *testing.T) {
	generator := newSentinelGenerator("device-id", "")
	requirements := generator.requirementsToken()
	if !strings.HasPrefix(requirements, "gAAAAAC") {
		t.Fatalf("requirements token prefix: %s", requirements[:16])
	}
	proof := generator.token("seed-value", "0000")
	if !strings.HasPrefix(proof, "gAAAAAB") || !strings.HasSuffix(proof, "~S") {
		t.Fatalf("proof token shape invalid")
	}
	if len(proof) < 40 {
		t.Fatalf("proof token too short: %d", len(proof))
	}
}

func TestSentinelDifficultyPrefix(t *testing.T) {
	generator := newSentinelGenerator("device-id", "")
	// difficulty "f" 的约束应能被满足；同一 seed 结果稳定可复现前缀格式
	token := generator.token("seed", "f")
	if !strings.HasPrefix(token, "gAAAAAB") {
		t.Fatalf("token prefix invalid: %s", token[:16])
	}
}
