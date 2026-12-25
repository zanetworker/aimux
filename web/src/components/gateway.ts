// The header's OpenShell gateway badge, from GET /api/health/remote.
// When remote.backend is not openshell the server answers status "unconfigured":
// the user never set a gateway up, so the header shows no badge at all. Red is
// only for a configured gateway that is unreachable.

export interface RemoteHealth {
  status?: string; // "connected" | "error" | "unconfigured"
  available?: boolean;
  message?: string;
}

export interface GatewayBadge {
  available: boolean;
  label: string;
  title: string;
}

export function gatewayBadge(h: RemoteHealth | null | undefined): GatewayBadge | null {
  if (!h) return null;
  if (h.status === 'unconfigured') return null;
  const available = h.available === true;
  return {
    available,
    label: available ? 'Gateway' : 'Gateway down',
    title: available ? 'OpenShell gateway connected' : (h.message || 'OpenShell gateway unreachable'),
  };
}
