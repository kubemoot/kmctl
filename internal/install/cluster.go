package install

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	authv1 "k8s.io/api/authorization/v1"
	corev1 "k8s.io/api/core/v1"
	apiextclient "k8s.io/apiextensions-apiserver/pkg/client/clientset/clientset"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/client-go/dynamic"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/tools/clientcmd"
	clientcmdapi "k8s.io/client-go/tools/clientcmd/api"
)

// NodeInfo is what the install reads of a node.
type NodeInfo struct {
	Name                 string
	AllocatableMemoryMiB int64
	Labels               map[string]string
	Arch                 string // .status.nodeInfo.architecture
	InternalIP           string // the node's InternalIP address, "" when it has none
}

// Cluster is the read side of a cluster the install needs: the preflight, the memory check and the
// readiness waits. It writes nothing; the install writes through kubectl and helm.
type Cluster interface {
	// ServerVersion is the Kubernetes major and minor.
	ServerVersion(ctx context.Context) (major, minor int, err error)
	// ServerGitVersion is the full version of the API server, such as v1.35.0.
	ServerGitVersion(ctx context.Context) (string, error)
	Nodes(ctx context.Context) ([]NodeInfo, error)
	HasDefaultStorageClass(ctx context.Context) (bool, error)
	// CanCreate asks whether the caller may create a resource ("namespaces", "customresourcedefinitions").
	CanCreate(ctx context.Context, group, resource string) (bool, error)
	// HasCRDGroup reports whether any CRD of the group (kubemoot.ai, cnpg.io) exists.
	HasCRDGroup(ctx context.Context, group string) (bool, error)
	// Fingerprint is the kube-system namespace UID and the API server URL: which cluster this is.
	Fingerprint(ctx context.Context) (uid, server string, err error)
	Get(ctx context.Context, gvr schema.GroupVersionResource, namespace, name string) (*unstructured.Unstructured, error)
	List(ctx context.Context, gvr schema.GroupVersionResource, namespace string) ([]unstructured.Unstructured, error)
}

// Kube is the kubeconfig the install reads: the user's contexts, and a private copy pinned to one.
type Kube interface {
	// Contexts lists the context names and the current one.
	Contexts() (names []string, current string, err error)
	// Pin writes a private kubeconfig for one context under dir and returns its path.
	Pin(contextName, dir string) (string, error)
	// Cluster reads the cluster of contextName (from the user's kubeconfig), or, when kubeconfig is
	// not empty, of the current context of that file.
	Cluster(contextName, kubeconfig string) (Cluster, error)
}

// FileKube is Kube over kubeconfig files, through the same loading rules kubectl uses.
type FileKube struct {
	Rules *clientcmd.ClientConfigLoadingRules
}

// Contexts implements Kube.
func (k FileKube) Contexts() ([]string, string, error) {
	cfg, err := k.Rules.Load()
	if err != nil {
		return nil, "", err
	}
	names := make([]string, 0, len(cfg.Contexts))
	for name := range cfg.Contexts {
		names = append(names, name)
	}
	slices.Sort(names)
	return names, cfg.CurrentContext, nil
}

// Pin implements Kube: the context, minified and flattened, in a file only the user can read.
func (k FileKube) Pin(contextName, dir string) (string, error) {
	raw, err := clientcmd.NewNonInteractiveDeferredLoadingClientConfig(k.Rules,
		&clientcmd.ConfigOverrides{CurrentContext: contextName}).RawConfig()
	if err != nil {
		return "", err
	}
	if _, ok := raw.Contexts[contextName]; !ok {
		return "", fmt.Errorf("no context named %s in your kubeconfig", contextName)
	}
	raw.CurrentContext = contextName
	if err := clientcmdapi.MinifyConfig(&raw); err != nil {
		return "", err
	}
	if err := clientcmdapi.FlattenConfig(&raw); err != nil {
		return "", err
	}
	path := filepath.Join(dir, "kubeconfig")
	if err := clientcmd.WriteToFile(raw, path); err != nil {
		return "", err
	}
	return path, os.Chmod(path, 0o600)
}

// Cluster implements Kube.
func (k FileKube) Cluster(contextName, kubeconfig string) (Cluster, error) {
	rules := k.Rules
	if kubeconfig != "" {
		rules = &clientcmd.ClientConfigLoadingRules{ExplicitPath: kubeconfig}
	}
	cc := clientcmd.NewNonInteractiveDeferredLoadingClientConfig(rules, &clientcmd.ConfigOverrides{CurrentContext: contextName})
	rest, err := cc.ClientConfig()
	if err != nil {
		return nil, err
	}
	cs, err := kubernetes.NewForConfig(rest)
	if err != nil {
		return nil, err
	}
	ext, err := apiextclient.NewForConfig(rest)
	if err != nil {
		return nil, err
	}
	dyn, err := dynamic.NewForConfig(rest)
	if err != nil {
		return nil, err
	}
	return &KubeCluster{Core: cs, Ext: ext, Dyn: dyn, Server: rest.Host}, nil
}

// KubeCluster is Cluster over client-go. Tests build it with the fake clients.
type KubeCluster struct {
	Core   kubernetes.Interface
	Ext    apiextclient.Interface
	Dyn    dynamic.Interface
	Server string
}

// ServerVersion implements Cluster.
func (c *KubeCluster) ServerVersion(context.Context) (int, int, error) {
	v, err := c.Core.Discovery().ServerVersion()
	if err != nil {
		return 0, 0, err
	}
	return atoiDigits(v.Major), atoiDigits(v.Minor), nil
}

// ServerGitVersion implements Cluster.
func (c *KubeCluster) ServerGitVersion(context.Context) (string, error) {
	v, err := c.Core.Discovery().ServerVersion()
	if err != nil {
		return "", err
	}
	return v.GitVersion, nil
}

// atoiDigits reads the leading digits ("35+" is 35, as providers add a suffix to the minor).
func atoiDigits(s string) int {
	n := 0
	for _, r := range s {
		if r < '0' || r > '9' {
			break
		}
		n = n*10 + int(r-'0')
	}
	return n
}

// Nodes implements Cluster.
func (c *KubeCluster) Nodes(ctx context.Context) ([]NodeInfo, error) {
	list, err := c.Core.CoreV1().Nodes().List(ctx, metav1.ListOptions{})
	if err != nil {
		return nil, err
	}
	out := make([]NodeInfo, 0, len(list.Items))
	for i := range list.Items {
		mem := list.Items[i].Status.Allocatable.Memory()
		info := NodeInfo{Name: list.Items[i].Name, AllocatableMemoryMiB: quantityMiB(mem), Labels: list.Items[i].Labels, Arch: list.Items[i].Status.NodeInfo.Architecture}
		for _, a := range list.Items[i].Status.Addresses {
			if a.Type == corev1.NodeInternalIP && info.InternalIP == "" {
				info.InternalIP = a.Address
			}
		}
		out = append(out, info)
	}
	return out, nil
}

func quantityMiB(q *resource.Quantity) int64 { return q.Value() / (1024 * 1024) }

// HasDefaultStorageClass implements Cluster.
func (c *KubeCluster) HasDefaultStorageClass(ctx context.Context) (bool, error) {
	list, err := c.Core.StorageV1().StorageClasses().List(ctx, metav1.ListOptions{})
	if err != nil {
		return false, err
	}
	for i := range list.Items {
		if list.Items[i].Annotations["storageclass.kubernetes.io/is-default-class"] == "true" {
			return true, nil
		}
	}
	return false, nil
}

// CanCreate implements Cluster.
func (c *KubeCluster) CanCreate(ctx context.Context, group, res string) (bool, error) {
	review := &authv1.SelfSubjectAccessReview{Spec: authv1.SelfSubjectAccessReviewSpec{
		ResourceAttributes: &authv1.ResourceAttributes{Verb: "create", Group: group, Resource: res},
	}}
	got, err := c.Core.AuthorizationV1().SelfSubjectAccessReviews().Create(ctx, review, metav1.CreateOptions{})
	if err != nil {
		return false, err
	}
	return got.Status.Allowed, nil
}

// HasCRDGroup implements Cluster.
func (c *KubeCluster) HasCRDGroup(ctx context.Context, group string) (bool, error) {
	list, err := c.Ext.ApiextensionsV1().CustomResourceDefinitions().List(ctx, metav1.ListOptions{})
	if err != nil {
		return false, err
	}
	for i := range list.Items {
		if strings.HasSuffix(list.Items[i].Name, "."+group) {
			return true, nil
		}
	}
	return false, nil
}

// Fingerprint implements Cluster.
func (c *KubeCluster) Fingerprint(ctx context.Context) (string, string, error) {
	ns, err := c.Core.CoreV1().Namespaces().Get(ctx, "kube-system", metav1.GetOptions{})
	if err != nil {
		return "", "", err
	}
	return string(ns.UID), c.Server, nil
}

// Get implements Cluster.
func (c *KubeCluster) Get(ctx context.Context, gvr schema.GroupVersionResource, namespace, name string) (*unstructured.Unstructured, error) {
	if namespace == "" {
		return c.Dyn.Resource(gvr).Get(ctx, name, metav1.GetOptions{})
	}
	return c.Dyn.Resource(gvr).Namespace(namespace).Get(ctx, name, metav1.GetOptions{})
}

// List implements Cluster.
func (c *KubeCluster) List(ctx context.Context, gvr schema.GroupVersionResource, namespace string) ([]unstructured.Unstructured, error) {
	var list *unstructured.UnstructuredList
	var err error
	if namespace == "" {
		list, err = c.Dyn.Resource(gvr).List(ctx, metav1.ListOptions{})
	} else {
		list, err = c.Dyn.Resource(gvr).Namespace(namespace).List(ctx, metav1.ListOptions{})
	}
	if err != nil {
		return nil, err
	}
	return list.Items, nil
}
