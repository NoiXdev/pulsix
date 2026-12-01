package mcp

import (
	"context"
	"net/http"

	"github.com/noixdev/pulsix/internal/tenancy"
)

// The waiting device tools (backlog 2.152): devices that enrolled through a
// rollout link which needs approval wait until a member with
// devices.approve approves or rejects them (backlog 3.137b). The tools are
// GET /rollout-devices and POST /rollout-devices/{hostId}/approve|reject,
// the routes the Agents page uses, so the decision's effects, its audit
// and the notifications are theirs. A decision acts as the token's member
// (owner decision 2026-12-01): only a personal assistant token is offered
// approve_device and reject_device, and the route refuses any other.

type waitingDeviceArgs struct {
	HostID string `json:"host_id" jsonschema:"the waiting device's host id, as list_waiting_devices reports it"`
}

// deviceDecisionNotes is what every decision says about who decides and
// what it notifies.
const deviceDecisionNotes = "You decide as the member this personal token belongs to, who needs devices.approve (by role or as an extra permission); the activity log names this token. Only a device list_waiting_devices shows is accepted; any other host is refused as not found. When no device is left waiting, the people chosen for waiting devices under Notifications get the all-clear. It pauses no schedule or trigger."

func deviceTools() []toolDef {
	const area = tenancy.AreaDevicesApprove
	return []toolDef{
		define("list_waiting_devices", "List waiting devices", "The devices that enrolled through a rollout link and wait for approval, oldest first: each with its host id, the device name, its operating system once the agent reported it, the rollout link and when it enrolled. A waiting device reports facts but is not monitored and runs no checks, and no other tool turns its monitoring or management on.",
			area, readTool, func(ctx context.Context, c *caller, _ noInput) (any, error) {
				return passGet(ctx, c, nil, "/rollout-devices")
			}),
		asMember(define("approve_device", "Approve device", "Approve a device waiting after a rollout link: its host's monitoring is turned on, so its agent receives its checks with its next heartbeat and it counts like every other host. "+deviceDecisionNotes,
			area, writeTool, func(ctx context.Context, c *caller, in waitingDeviceArgs) (any, error) {
				return send(ctx, c, http.MethodPost, nil, "", "/rollout-devices/%s/approve", in.HostID)
			})),
		asMember(define("reject_device", "Reject device", "Reject a device waiting after a rollout link: its host is deleted with its agent's certificates, so the agent is refused from then on, and its open connections are cut. This cannot be undone; the device would have to be connected again through a rollout link, and it still counts against its link's device limit. "+deviceDecisionNotes,
			area, destructiveTool, func(ctx context.Context, c *caller, in waitingDeviceArgs) (any, error) {
				return send(ctx, c, http.MethodPost, nil, "", "/rollout-devices/%s/reject", in.HostID)
			})),
	}
}
