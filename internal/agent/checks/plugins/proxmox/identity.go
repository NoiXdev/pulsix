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
// install, keeps the CA.
func identity(fingerprint, clusterName, nodeName string) string {
	if clusterName == "" {
		return "sha256:" + fingerprint + "/node:" + nodeName
	}
	return "sha256:" + fingerprint + "/cluster:" + clusterName
}
