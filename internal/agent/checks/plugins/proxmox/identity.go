package proxmox

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/pem"
	"errors"
	"fmt"
)

// rootCAPath is the cluster's root CA; every node of a cluster shares it.
const rootCAPath = "/etc/pve/pve-root-ca.pem"

var errNoCA = errors.New("the cluster root CA is not a PEM certificate")

// caFingerprint is the SHA-256 of the root CA certificate's DER, lowercase
// hex.
func caFingerprint(src Source) (string, error) {
	b, err := src.ReadFile(rootCAPath)
	if err != nil {
		return "", fmt.Errorf("read %s: %w", rootCAPath, err)
	}
	block, _ := pem.Decode(b)
	if block == nil || block.Type != "CERTIFICATE" {
		return "", errNoCA
	}
	sum := sha256.Sum256(block.Bytes)
	return hex.EncodeToString(sum[:]), nil
}

// identity is the cluster's key (spec "Cluster identity"): the root CA's
// fingerprint together with the cluster's name, or for a standalone node
// the node's name — a node separated from its cluster, or a cloned
// install, keeps the CA. It is sent as a SHA-256 digest of those parts
// (fix round 1, M5): a digest says nothing about the names, so the agent
// sends it unredacted, and every node computes the same key whatever its
// own agent.yaml secrets are — redacting a name inside the key would
// split one cluster in two.
func identity(fingerprint, clusterName, nodeName string) string {
	part := "cluster\x00" + clusterName
	if clusterName == "" {
		part = "node\x00" + nodeName
	}
	sum := sha256.Sum256([]byte("pve-root-ca\x00" + fingerprint + "\x00" + part))
	return "sha256:" + hex.EncodeToString(sum[:])
}
