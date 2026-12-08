package api

import (
	"errors"
	"net/http"
	"regexp"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	apierrors "k8s.io/apimachinery/pkg/api/errors"

	"github.com/roundjob/roundjob/internal/k8s/cronjob"
	"github.com/roundjob/roundjob/internal/store"
)

var clusterNameRe = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,62}$`)

type clusterBody struct {
	Name               string `json:"name"`
	APIServer          string `json:"apiServer"`
	KubeconfigPath     string `json:"kubeconfigPath"`
	InCluster          bool   `json:"inCluster"`
	NamespaceAllowlist string `json:"namespaceAllowlist"`
	Token              string `json:"token"`
	BearerToken        string `json:"bearerToken"`
	Kubeconfig         string `json:"kubeconfig"`
	ClientCertificate  string `json:"clientCertificate"`
	Password           string `json:"password"`
}

func (s *Server) listClusters(w http.ResponseWriter, r *http.Request) {
	if !s.k8sReady(w) {
		return
	}
	items, err := s.repo.ListClusters(r.Context())
	if err != nil {
		s.mapStore(w, err)
		return
	}
	views := make([]clusterView, 0, len(items))
	for _, c := range items {
		views = append(views, toClusterView(c))
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": views})
}

func (s *Server) getCluster(w http.ResponseWriter, r *http.Request) {
	if !s.k8sReady(w) {
		return
	}
	c, err := s.repo.GetClusterByName(r.Context(), chi.URLParam(r, "name"))
	if err != nil {
		s.mapStore(w, err)
		return
	}
	writeJSON(w, http.StatusOK, toClusterView(c))
}

func (s *Server) createCluster(w http.ResponseWriter, r *http.Request) {
	if !s.k8sReady(w) {
		return
	}
	c, ok := s.readCluster(w, r, "")
	if !ok {
		return
	}
	if !s.finishCluster(w, &c) {
		return
	}
	out, err := s.repo.CreateCluster(r.Context(), c)
	if err != nil {
		s.mapStore(w, err)
		return
	}
	s.audit(r, "cluster.create", out.Name)
	writeJSON(w, http.StatusCreated, toClusterView(out))
}

func (s *Server) updateCluster(w http.ResponseWriter, r *http.Request) {
	if !s.k8sReady(w) {
		return
	}
	c, ok := s.readCluster(w, r, chi.URLParam(r, "name"))
	if !ok {
		return
	}
	cur, err := s.repo.GetClusterByName(r.Context(), chi.URLParam(r, "name"))
	if err != nil {
		s.mapStore(w, err)
		return
	}
	// The API never returns the path, so an empty value on edit keeps the stored file.
	if strings.TrimSpace(c.KubeconfigPath) == "" && !c.InCluster {
		c.KubeconfigPath = cur.KubeconfigPath
	}
	if !s.finishCluster(w, &c) {
		return
	}
	c.ID = cur.ID
	out, err := s.repo.UpdateCluster(r.Context(), c)
	if err != nil {
		s.mapStore(w, err)
		return
	}
	if s.k8s != nil {
		s.k8s.ForgetClient(out.ID)
	}
	s.audit(r, "cluster.update", out.Name)
	writeJSON(w, http.StatusOK, toClusterView(out))
}

func (s *Server) deleteCluster(w http.ResponseWriter, r *http.Request) {
	if !s.k8sReady(w) {
		return
	}
	cur, err := s.repo.GetClusterByName(r.Context(), chi.URLParam(r, "name"))
	if err != nil {
		s.mapStore(w, err)
		return
	}
	if err := s.repo.DeleteCluster(r.Context(), cur.ID); err != nil {
		s.mapStore(w, err)
		return
	}
	if s.k8s != nil {
		s.k8s.ForgetClient(cur.ID)
	}
	s.audit(r, "cluster.delete", cur.Name)
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) readCluster(w http.ResponseWriter, r *http.Request, pathName string) (store.Cluster, bool) {
	var body clusterBody
	if err := readJSON(r, &body); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid json")
		return store.Cluster{}, false
	}
	if body.Token != "" || body.BearerToken != "" || body.Kubeconfig != "" || body.ClientCertificate != "" || body.Password != "" {
		writeErr(w, http.StatusBadRequest, "secrets must be files, environment, or Kubernetes Secrets, never the database")
		return store.Cluster{}, false
	}
	if pathName != "" {
		body.Name = pathName
	}
	body.Name = strings.TrimSpace(body.Name)
	body.APIServer = strings.TrimSpace(body.APIServer)
	body.KubeconfigPath = strings.TrimSpace(body.KubeconfigPath)
	body.NamespaceAllowlist = strings.TrimSpace(body.NamespaceAllowlist)
	if !clusterNameRe.MatchString(body.Name) {
		writeErr(w, http.StatusBadRequest, "cluster name must be a DNS label")
		return store.Cluster{}, false
	}
	return store.Cluster{
		Name: body.Name, APIServer: body.APIServer, KubeconfigPath: body.KubeconfigPath,
		InCluster: body.InCluster, NamespaceAllowlist: body.NamespaceAllowlist,
	}, true
}

// clusterView is the console projection. kubeconfigPath is omitted so a
// viewer cannot learn a filesystem path that may hold a bearer token.
type clusterView struct {
	ID                   int64     `json:"id"`
	Name                 string    `json:"name"`
	APIServer            string    `json:"apiServer,omitempty"`
	KubeconfigConfigured bool      `json:"kubeconfigConfigured"`
	InCluster            bool      `json:"inCluster"`
	NamespaceAllowlist   string    `json:"namespaceAllowlist"`
	CreatedAt            time.Time `json:"createdAt"`
	UpdatedAt            time.Time `json:"updatedAt"`
}

func toClusterView(c store.Cluster) clusterView {
	return clusterView{
		ID: c.ID, Name: c.Name, APIServer: c.APIServer,
		KubeconfigConfigured: strings.TrimSpace(c.KubeconfigPath) != "",
		InCluster:            c.InCluster,
		NamespaceAllowlist:   c.NamespaceAllowlist,
		CreatedAt:            c.CreatedAt, UpdatedAt: c.UpdatedAt,
	}
}

func (s *Server) finishCluster(w http.ResponseWriter, c *store.Cluster) bool {
	if err := cronjob.ValidateConnection(s.k8sPolicy, *c); err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return false
	}
	allow, err := cronjob.NormalizeAllowlist(s.cfg.K8sNamespaceAllowlist, c.NamespaceAllowlist)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return false
	}
	c.NamespaceAllowlist = allow
	if err := cronjob.CheckAPIServer(s.k8sPolicy, *c); err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return false
	}
	return true
}

func (s *Server) listCronJobs(w http.ResponseWriter, r *http.Request) {
	if !s.k8sReady(w) {
		return
	}
	items, err := s.k8s.List(r.Context(), r.URL.Query().Get("cluster"), r.URL.Query().Get("namespace"))
	if err != nil {
		s.mapK8s(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": items})
}

func (s *Server) getCronJob(w http.ResponseWriter, r *http.Request) {
	if !s.k8sReady(w) {
		return
	}
	view, err := s.k8s.Get(r.Context(), chi.URLParam(r, "cluster"), chi.URLParam(r, "namespace"), chi.URLParam(r, "name"))
	if err != nil {
		s.mapK8s(w, err)
		return
	}
	writeJSON(w, http.StatusOK, view)
}

func (s *Server) updateCronJob(w http.ResponseWriter, r *http.Request) {
	if !s.k8sReady(w) {
		return
	}
	var upd cronjob.Update
	if err := readJSON(r, &upd); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid json")
		return
	}
	cluster, namespace, name := chi.URLParam(r, "cluster"), chi.URLParam(r, "namespace"), chi.URLParam(r, "name")
	view, err := s.k8s.Update(r.Context(), cluster, namespace, name, upd)
	if err != nil {
		s.mapK8s(w, err)
		return
	}
	s.audit(r, "cronjob.update", cluster+"/"+namespace+"/"+name)
	writeJSON(w, http.StatusOK, view)
}

func (s *Server) suspendCronJob(suspend bool) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if !s.k8sReady(w) {
			return
		}
		var (
			view cronjob.View
			err  error
		)
		if suspend {
			view, err = s.k8s.Suspend(r.Context(), chi.URLParam(r, "cluster"), chi.URLParam(r, "namespace"), chi.URLParam(r, "name"))
		} else {
			view, err = s.k8s.Resume(r.Context(), chi.URLParam(r, "cluster"), chi.URLParam(r, "namespace"), chi.URLParam(r, "name"))
		}
		if err != nil {
			s.mapK8s(w, err)
			return
		}
		action := "cronjob.resume"
		if suspend {
			action = "cronjob.pause"
		}
		s.audit(r, action, chi.URLParam(r, "cluster")+"/"+chi.URLParam(r, "namespace")+"/"+chi.URLParam(r, "name"))
		writeJSON(w, http.StatusOK, view)
	}
}

func (s *Server) cronJobNext(w http.ResponseWriter, r *http.Request) {
	if !s.k8sReady(w) {
		return
	}
	n := queryInt(r, "n", 5)
	schedule := r.URL.Query().Get("schedule")
	tz := strings.TrimSpace(r.URL.Query().Get("timeZone"))
	times, err := cronjob.NextTimes(schedule, tz, time.Now(), n)
	if err != nil {
		s.mapK8s(w, err)
		return
	}
	out := make([]string, len(times))
	for i, ts := range times {
		out[i] = ts.Format(time.RFC3339)
	}
	writeJSON(w, http.StatusOK, map[string]any{"next": out, "timeZone": tz})
}

func (s *Server) triggerCronJob(w http.ResponseWriter, r *http.Request) {
	if !s.k8sReady(w) {
		return
	}
	cluster, namespace, cronName := chi.URLParam(r, "cluster"), chi.URLParam(r, "namespace"), chi.URLParam(r, "name")
	name, err := s.k8s.Trigger(r.Context(), cluster, namespace, cronName)
	if err != nil {
		s.mapK8s(w, err)
		return
	}
	s.audit(r, "cronjob.trigger", cluster+"/"+namespace+"/"+cronName)
	writeJSON(w, http.StatusCreated, map[string]string{"jobName": name})
}

func (s *Server) mapK8s(w http.ResponseWriter, err error) {
	if err == nil {
		return
	}
	var input *cronjob.InputError
	switch {
	case errors.As(err, &input):
		writeErr(w, http.StatusBadRequest, input.Error())
	case errors.Is(err, store.ErrNotFound) || apierrors.IsNotFound(err):
		writeErr(w, http.StatusNotFound, "not found")
	case apierrors.IsInvalid(err) || apierrors.IsBadRequest(err):
		s.log.Error("k8s", "err", err)
		writeErr(w, http.StatusBadRequest, publicK8sMessage(err))
	case apierrors.IsForbidden(err) || apierrors.IsUnauthorized(err):
		s.log.Error("k8s", "err", err)
		writeErr(w, http.StatusBadGateway, publicK8sMessage(err))
	default:
		if strings.Contains(strings.ToLower(err.Error()), "not found") {
			s.log.Error("k8s", "err", err)
			writeErr(w, http.StatusNotFound, "not found")
			return
		}
		s.log.Error("k8s", "err", err)
		writeErr(w, http.StatusBadGateway, "kubernetes request failed")
	}
}

// publicK8sMessage returns API-server text for status errors and a fixed
// string otherwise. Local kubeconfig paths stay in the log, not the body.
func publicK8sMessage(err error) string {
	var status apierrors.APIStatus
	if errors.As(err, &status) {
		if msg := strings.TrimSpace(status.Status().Message); msg != "" {
			return msg
		}
	}
	return "kubernetes request failed"
}
