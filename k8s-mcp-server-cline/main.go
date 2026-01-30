package main

import (
	"context"
	"fmt"
	"log"
	"net/http"
	"os"
	"strings"

	"github.com/mark3labs/mcp-go/mcp"
	"github.com/mark3labs/mcp-go/server"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/tools/clientcmd"
)

var clientset *kubernetes.Clientset

func main() {
	if err := initK8sClient(); err != nil {
		log.Fatalf("Failed to initialize K8s client: %v", err)
	}

	s := server.NewMCPServer(
		"Kubernetes MCP Server",
		"1.0.0",
		server.WithToolCapabilities(false),
	)

	registerTools(s)

	// Check for HTTP mode
	if os.Getenv("MCP_HTTP") == "true" {
		port := os.Getenv("MCP_PORT")
		if port == "" {
			port = "8080"
		}
		log.Printf("Starting Kubernetes MCP Server on HTTP port %s...", port)

		sseServer := server.NewSSEServer(s)
		log.Fatal(http.ListenAndServe(":"+port, sseServer))
	} else {
		log.Println("Starting Kubernetes MCP Server (stdio)...")
		if err := server.ServeStdio(s); err != nil {
			log.Fatalf("Server error: %v", err)
		}
	}
}

func initK8sClient() error {
	kubeconfig := os.Getenv("KUBECONFIG")
	if kubeconfig == "" {
		kubeconfig = os.Getenv("HOME") + "/.kube/config"
	}

	config, err := clientcmd.BuildConfigFromFlags("", kubeconfig)
	if err != nil {
		return fmt.Errorf("failed to build config: %w", err)
	}

	clientset, err = kubernetes.NewForConfig(config)
	if err != nil {
		return fmt.Errorf("failed to create clientset: %w", err)
	}
	return nil
}

func registerTools(s *server.MCPServer) {
	// List Namespaces
	s.AddTool(mcp.NewTool("list_namespaces",
		mcp.WithDescription("List all namespaces in the cluster"),
	), listNamespacesHandler)

	// List Pods
	s.AddTool(mcp.NewTool("list_pods",
		mcp.WithDescription("List pods in a namespace"),
		mcp.WithString("namespace", mcp.Required(), mcp.Description("Kubernetes namespace")),
		mcp.WithString("label_selector", mcp.Description("Label selector (e.g., app=nginx)")),
	), listPodsHandler)

	// Get Pod
	s.AddTool(mcp.NewTool("get_pod",
		mcp.WithDescription("Get detailed information about a pod"),
		mcp.WithString("namespace", mcp.Required(), mcp.Description("Kubernetes namespace")),
		mcp.WithString("name", mcp.Required(), mcp.Description("Pod name")),
	), getPodHandler)

	// List Deployments
	s.AddTool(mcp.NewTool("list_deployments",
		mcp.WithDescription("List deployments in a namespace"),
		mcp.WithString("namespace", mcp.Required(), mcp.Description("Kubernetes namespace")),
	), listDeploymentsHandler)

	// Scale Deployment
	s.AddTool(mcp.NewTool("scale_deployment",
		mcp.WithDescription("Scale a deployment"),
		mcp.WithString("namespace", mcp.Required(), mcp.Description("Kubernetes namespace")),
		mcp.WithString("name", mcp.Required(), mcp.Description("Deployment name")),
		mcp.WithNumber("replicas", mcp.Required(), mcp.Description("Number of replicas")),
	), scaleDeploymentHandler)

	// Get Pod Logs
	s.AddTool(mcp.NewTool("get_pod_logs",
		mcp.WithDescription("Get logs from a pod"),
		mcp.WithString("namespace", mcp.Required(), mcp.Description("Kubernetes namespace")),
		mcp.WithString("name", mcp.Required(), mcp.Description("Pod name")),
		mcp.WithNumber("tail_lines", mcp.Description("Lines from end (default: 100)")),
	), getPodLogsHandler)

	// List Services
	s.AddTool(mcp.NewTool("list_services",
		mcp.WithDescription("List services in a namespace"),
		mcp.WithString("namespace", mcp.Required(), mcp.Description("Kubernetes namespace")),
	), listServicesHandler)

	// Get Cluster Info
	s.AddTool(mcp.NewTool("get_cluster_info",
		mcp.WithDescription("Get cluster information"),
	), getClusterInfoHandler)
}

// ============ HANDLERS ============

func listNamespacesHandler(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	namespaces, err := clientset.CoreV1().Namespaces().List(ctx, metav1.ListOptions{})
	if err != nil {
		return mcp.NewToolResultError(fmt.Sprintf("Failed: %v", err)), nil
	}

	var result strings.Builder
	result.WriteString("📁 Namespaces:\n\n")
	for _, ns := range namespaces.Items {
		status := "🟢"
		if ns.Status.Phase != "Active" {
			status = "🔴"
		}
		result.WriteString(fmt.Sprintf("%s %s\n", status, ns.Name))
	}
	result.WriteString(fmt.Sprintf("\nTotal: %d", len(namespaces.Items)))
	return mcp.NewToolResultText(result.String()), nil
}

func listPodsHandler(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	namespace, _ := req.RequireString("namespace")
	labelSelector := req.GetString("label_selector", "")

	opts := metav1.ListOptions{}
	if labelSelector != "" {
		opts.LabelSelector = labelSelector
	}

	pods, err := clientset.CoreV1().Pods(namespace).List(ctx, opts)
	if err != nil {
		return mcp.NewToolResultError(fmt.Sprintf("Failed: %v", err)), nil
	}

	var result strings.Builder
	result.WriteString(fmt.Sprintf("🔷 Pods in '%s':\n\n", namespace))
	result.WriteString(fmt.Sprintf("%-45s %-12s %-10s\n", "NAME", "STATUS", "RESTARTS"))
	result.WriteString(strings.Repeat("-", 70) + "\n")

	for _, pod := range pods.Items {
		restarts := int32(0)
		for _, cs := range pod.Status.ContainerStatuses {
			restarts += cs.RestartCount
		}
		icon := getStatusIcon(string(pod.Status.Phase))
		result.WriteString(fmt.Sprintf("%s %-43s %-12s %-10d\n",
			icon, truncate(pod.Name, 43), pod.Status.Phase, restarts))
	}
	result.WriteString(fmt.Sprintf("\nTotal: %d pods", len(pods.Items)))
	return mcp.NewToolResultText(result.String()), nil
}

func getPodHandler(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	namespace, _ := req.RequireString("namespace")
	name, _ := req.RequireString("name")

	pod, err := clientset.CoreV1().Pods(namespace).Get(ctx, name, metav1.GetOptions{})
	if err != nil {
		return mcp.NewToolResultError(fmt.Sprintf("Failed: %v", err)), nil
	}

	var result strings.Builder
	result.WriteString(fmt.Sprintf("🔷 Pod: %s/%s\n\n", namespace, name))
	result.WriteString(fmt.Sprintf("Status: %s %s\n", getStatusIcon(string(pod.Status.Phase)), pod.Status.Phase))
	result.WriteString(fmt.Sprintf("Node:   %s\n", pod.Spec.NodeName))
	result.WriteString(fmt.Sprintf("IP:     %s\n", pod.Status.PodIP))

	result.WriteString("\nContainers:\n")
	for _, c := range pod.Spec.Containers {
		result.WriteString(fmt.Sprintf("  📦 %s (%s)\n", c.Name, c.Image))
	}
	return mcp.NewToolResultText(result.String()), nil
}

func listDeploymentsHandler(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	namespace, _ := req.RequireString("namespace")

	deps, err := clientset.AppsV1().Deployments(namespace).List(ctx, metav1.ListOptions{})
	if err != nil {
		return mcp.NewToolResultError(fmt.Sprintf("Failed: %v", err)), nil
	}

	var result strings.Builder
	result.WriteString(fmt.Sprintf("🚀 Deployments in '%s':\n\n", namespace))
	result.WriteString(fmt.Sprintf("%-40s %-15s\n", "NAME", "READY"))
	result.WriteString(strings.Repeat("-", 60) + "\n")

	for _, dep := range deps.Items {
		ready := fmt.Sprintf("%d/%d", dep.Status.ReadyReplicas, *dep.Spec.Replicas)
		result.WriteString(fmt.Sprintf("%-40s %-15s\n", truncate(dep.Name, 40), ready))
	}
	result.WriteString(fmt.Sprintf("\nTotal: %d", len(deps.Items)))
	return mcp.NewToolResultText(result.String()), nil
}

func scaleDeploymentHandler(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	namespace, _ := req.RequireString("namespace")
	name, _ := req.RequireString("name")
	replicas, _ := req.RequireFloat("replicas")

	dep, err := clientset.AppsV1().Deployments(namespace).Get(ctx, name, metav1.GetOptions{})
	if err != nil {
		return mcp.NewToolResultError(fmt.Sprintf("Failed: %v", err)), nil
	}

	oldReplicas := *dep.Spec.Replicas
	replicaCount := int32(replicas)
	dep.Spec.Replicas = &replicaCount

	_, err = clientset.AppsV1().Deployments(namespace).Update(ctx, dep, metav1.UpdateOptions{})
	if err != nil {
		return mcp.NewToolResultError(fmt.Sprintf("Failed: %v", err)), nil
	}

	return mcp.NewToolResultText(fmt.Sprintf("✅ Scaled %s/%s: %d → %d replicas",
		namespace, name, oldReplicas, replicaCount)), nil
}

func getPodLogsHandler(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	namespace, _ := req.RequireString("namespace")
	name, _ := req.RequireString("name")
	tailLines := req.GetFloat("tail_lines", 100)

	tail := int64(tailLines)

	opts := &corev1.PodLogOptions{TailLines: &tail}
	stream, err := clientset.CoreV1().Pods(namespace).GetLogs(name, opts).Stream(ctx)
	if err != nil {
		return mcp.NewToolResultError(fmt.Sprintf("Failed: %v", err)), nil
	}
	defer stream.Close()

	buf := new(strings.Builder)
	buf.WriteString(fmt.Sprintf("📜 Logs for %s/%s [last %d lines]:\n\n", namespace, name, int(tailLines)))

	logBytes := make([]byte, 32*1024)
	for {
		n, err := stream.Read(logBytes)
		if n > 0 {
			buf.Write(logBytes[:n])
		}
		if err != nil {
			break
		}
	}
	return mcp.NewToolResultText(buf.String()), nil
}

func listServicesHandler(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	namespace, _ := req.RequireString("namespace")

	svcs, err := clientset.CoreV1().Services(namespace).List(ctx, metav1.ListOptions{})
	if err != nil {
		return mcp.NewToolResultError(fmt.Sprintf("Failed: %v", err)), nil
	}

	var result strings.Builder
	result.WriteString(fmt.Sprintf("🌐 Services in '%s':\n\n", namespace))
	result.WriteString(fmt.Sprintf("%-30s %-15s %-20s\n", "NAME", "TYPE", "CLUSTER-IP"))
	result.WriteString(strings.Repeat("-", 70) + "\n")

	for _, svc := range svcs.Items {
		result.WriteString(fmt.Sprintf("%-30s %-15s %-20s\n",
			truncate(svc.Name, 30), svc.Spec.Type, svc.Spec.ClusterIP))
	}
	result.WriteString(fmt.Sprintf("\nTotal: %d", len(svcs.Items)))
	return mcp.NewToolResultText(result.String()), nil
}

func getClusterInfoHandler(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	nodes, err := clientset.CoreV1().Nodes().List(ctx, metav1.ListOptions{})
	if err != nil {
		return mcp.NewToolResultError(fmt.Sprintf("Failed: %v", err)), nil
	}

	namespaces, _ := clientset.CoreV1().Namespaces().List(ctx, metav1.ListOptions{})

	var result strings.Builder
	result.WriteString("☸️  Kubernetes Cluster Info\n\n")
	result.WriteString(fmt.Sprintf("Nodes:      %d\n", len(nodes.Items)))
	result.WriteString(fmt.Sprintf("Namespaces: %d\n\n", len(namespaces.Items)))

	result.WriteString(fmt.Sprintf("%-25s %-10s %-20s\n", "NODE", "STATUS", "VERSION"))
	result.WriteString(strings.Repeat("-", 60) + "\n")

	for _, node := range nodes.Items {
		status := "NotReady"
		for _, c := range node.Status.Conditions {
			if c.Type == "Ready" && c.Status == "True" {
				status = "Ready"
			}
		}
		result.WriteString(fmt.Sprintf("%-25s %-10s %-20s\n",
			truncate(node.Name, 25), status, node.Status.NodeInfo.KubeletVersion))
	}
	return mcp.NewToolResultText(result.String()), nil
}

// ============ HELPERS ============

func getStatusIcon(status string) string {
	switch status {
	case "Running":
		return "🟢"
	case "Pending":
		return "🟡"
	case "Succeeded":
		return "✅"
	case "Failed":
		return "🔴"
	default:
		return "⚪"
	}
}

func truncate(s string, max int) string {
	if len(s) <= max {
		return s
	}
	return s[:max-3] + "..."
}
