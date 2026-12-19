// @ts-check
import { defineConfig } from 'astro/config';
import starlight from '@astrojs/starlight';

export default defineConfig({
	site: 'https://aimux.ai',
	integrations: [
		starlight({
			title: 'aimux',
			description: 'Tame the agent sprawl. Find every agent session. Jump into any of them. Trace what they did. Judge if it was good.',
			social: [{ icon: 'github', label: 'GitHub', href: 'https://github.com/zanetworker/aimux' }],
			customCss: ['./src/styles/custom.css'],
			sidebar: [
				{ label: 'Home', slug: '' },
				{ label: 'Getting Started', slug: 'getting-started' },
				{ label: 'Configuration', slug: 'configuration' },
				{
					label: 'Guides',
					items: [
						{ label: 'Web Dashboard', slug: 'guides/web-dashboard' },
						{ label: 'TUI Keybindings', slug: 'guides/tui-keybindings' },
						{ label: 'Launch Modes', slug: 'guides/launch-modes' },
					{ label: 'Remote Sandboxes', slug: 'guides/remote-sandboxes' },
						{ label: 'Tracing & Annotations', slug: 'guides/tracing' },
						{ label: 'Cost Tracking', slug: 'guides/cost-tracking' },
						{ label: 'Session Timeline', slug: 'guides/session-timeline' },
						{ label: 'Evals', slug: 'guides/evals' },
						{ label: 'Notifications', slug: 'guides/notifications' },
						{ label: 'Plugins', slug: 'guides/plugins' },
						{ label: 'Tasks Integration', slug: 'guides/tasks' },
						{ label: 'MLflow Integration', slug: 'guides/mlflow-integration' },
						{ label: 'Agent Usage', slug: 'guides/agent-usage' },
						{ label: 'MCP Proxy', slug: 'guides/mcp-proxy' },
						{ label: 'Servers and Secrets', slug: 'guides/servers' },
						{ label: 'Profiles', slug: 'guides/profiles' },
						{ label: 'Wingman', slug: 'guides/wingman' },
						{ label: 'Chat with Sessions', slug: 'guides/chat' },
						{ label: 'Remote Access', slug: 'guides/remote-access' },
						{ label: 'Upgrading the Services', slug: 'guides/upgrading-services' },
						{ label: 'Parts and Their Settings', slug: 'guides/parts' },
						{ label: 'Handing Issues to Agents', slug: 'guides/agent-tasks' },
						{ label: 'Troubleshooting', slug: 'guides/troubleshooting' },
					],
				},
				{
					label: 'Advanced',
					items: [
						{ label: 'Adding a Provider', slug: 'advanced/adding-a-provider' },
						{ label: 'Kubernetes Quickstart', slug: 'advanced/k8s-quickstart' },
						{ label: 'Profile to Sandbox', slug: 'advanced/profile-to-sandbox' },
						{ label: 'Model proxy channels', slug: 'advanced/model-proxy-channels' },
					],
				},
			],
		}),
	],
});
