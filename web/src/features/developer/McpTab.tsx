import { Link } from '@tanstack/react-router';
import { Copy } from 'lucide-react';
import { useAssistantTools } from '../../api/hooks/useAssistantTools.ts';
import type { AssistantTool } from '../../api/types.ts';
import { useT } from '../../i18n/useT.ts';
import { roleLabel } from '../../i18n/roleLabel.ts';
import { may } from '../../lib/roles.ts';
import { Pill, Tag } from '../../ui/badge.tsx';
import { QueryLoading } from '../../ui/QueryState.tsx';
import { Card } from '../../ui/table.tsx';
import { useCopy } from '../../ui/useCopy.ts';
import { useQueryGuard } from '../../ui/useQueryGuard.tsx';
import { groupByArea } from './catalogue.ts';

const LINK = 'text-foreground underline underline-offset-2';

/**
 * McpTab is the catalogue of the assistant's tools (backlog 2.153): the
 * server generates it from the assistant endpoint's own tool list, so it
 * never drifts. It names whether assistant access is on, the addresses to
 * connect to and where assistant tokens are made, then every tool grouped
 * by the token area that unlocks it. Tools the member's role cannot use
 * say what they need in a pill (their name muted), never hidden. The
 * tool texts stay English, as the assistant reads them.
 */
export function McpTab({ org, role }: { org: string; role: string | undefined }) {
  const t = useT();
  const m = t.developer.mcp;
  const catalogue = useAssistantTools(org);
  const guard = useQueryGuard(catalogue);
  if (guard) return guard;
  if (!catalogue.data) return <QueryLoading />;
  const data = catalogue.data;
  const origin = window.location.origin;
  const groups = groupByArea(data.tools);
  return (
    <>
      <Card className="gap-3 p-5">
        <div className="flex flex-wrap items-center gap-2 text-[13px]">
          <Pill tone={data.assistant_enabled ? 'ok' : 'unknown'}>{data.assistant_enabled ? m.on : m.off}</Pill>
          {data.assistant_enabled ? (
            <span>{m.switchOn}</span>
          ) : may(role, 'org.settings.write') ? (
            <span>
              {m.switchOff}{' '}
              <Link to="/o/$org/settings/general" params={{ org }} className={LINK}>
                {m.switchLink}
              </Link>
            </span>
          ) : (
            <span>{m.switchOffNoLink}</span>
          )}
        </div>
        <h2 className="text-[15px] font-semibold">{m.connectTitle}</h2>
        <Address label={m.orgEndpoint} value={origin + data.endpoint_path} />
        <Address label={m.personalEndpoint} value={origin + data.personal_endpoint_path} />
        <p className="text-[13px] text-muted-foreground">{m.tokensText}</p>
        <ul className="ml-4 list-disc text-[13px]">
          <li>
            <Link to="/account/tokens" className={LINK}>
              {m.personalToken}
            </Link>
          </li>
          <li>
            {may(role, 'tokens.manage') ? (
              <Link to="/o/$org/settings/tokens" params={{ org }} className={LINK}>
                {m.orgToken}
              </Link>
            ) : (
              m.orgTokenAdmin
            )}
          </li>
        </ul>
        <p className="text-[13px] text-muted-foreground">{m.guideHint}</p>
      </Card>

      <div className="flex flex-col gap-1">
        <h2 className="text-[15px] font-semibold">{m.toolsTitle(data.tools.length)}</h2>
        <p className="text-[13px] text-muted-foreground">{m.englishNote}</p>
        <p className="text-[13px] text-muted-foreground">{m.offerNote}</p>
      </div>
      {groups.map((g) => (
        <section key={g.area} aria-labelledby={`area-${g.area}`} className="flex flex-col gap-2">
          <h3 id={`area-${g.area}`} className="flex items-center gap-2 text-[13px] font-semibold">
            {(t.tokens.areas.labels as Record<string, string>)[g.area] ?? g.area}
            <Tag>{g.area}</Tag>
          </h3>
          <Card>
            {g.tools.map((tool) => (
              <ToolEntry key={tool.name} tool={tool} />
            ))}
          </Card>
        </section>
      ))}
    </>
  );
}

function Address({ label, value }: { label: string; value: string }) {
  const m = useT().developer.mcp;
  const copy = useCopy();
  return (
    <div className="flex flex-col gap-1">
      <span className="text-xs text-muted-foreground">{label}</span>
      <div className="flex items-center gap-2 rounded-md border border-border bg-background">
        <code className="min-w-0 flex-1 overflow-x-auto whitespace-pre p-2 font-mono text-xs">{value}</code>
        <button
          type="button"
          aria-label={m.copyAddress(label)}
          title={m.copyAddress(label)}
          onClick={() => void copy(value)}
          className="m-1 shrink-0 rounded p-1.5 text-muted-foreground hover:bg-muted hover:text-foreground"
        >
          <Copy size={14} aria-hidden="true" />
        </button>
      </div>
    </div>
  );
}

function ToolEntry({ tool }: { tool: AssistantTool }) {
  const t = useT();
  const m = t.developer.mcp;
  const role = roleLabel(t, tool.minimum_role);
  const needs = tool.extra_permissions.length > 0 ? m.needsOrExtra(role, tool.extra_permissions.join(', ')) : m.needs(role);
  return (
    <article
      aria-labelledby={`tool-${tool.name}`}
      data-available={tool.available}
      className="flex flex-col gap-2 border-b border-border px-4 py-3 last:border-b-0"
    >
      <div className="flex flex-wrap items-center gap-2">
        {/* An unavailable tool says so in its pill; only the name takes the
            muted colour, so no text drops below readable contrast. */}
        <code id={`tool-${tool.name}`} className={`font-mono text-[13px] font-semibold ${tool.available ? '' : 'text-muted-foreground'}`}>
          {tool.name}
        </code>
        <span lang="en" className="text-[13px] text-muted-foreground">
          {tool.title}
        </span>
        <span className="ml-auto flex flex-wrap items-center gap-1.5">
          {tool.destructive ? (
            <Pill tone="crit">{m.destructive}</Pill>
          ) : tool.read_only ? (
            <Pill tone="ok">{m.readOnly}</Pill>
          ) : (
            <Pill tone="warn">{m.write}</Pill>
          )}
          {tool.personal_only && <Pill tone="accent">{m.personalOnly}</Pill>}
          {!tool.available && (
            <span title={m.unavailable}>
              <Pill tone="unknown">{needs}</Pill>
            </span>
          )}
        </span>
      </div>
      <p lang="en" className="text-[13px]">
        {tool.description}
      </p>
      <p className="text-xs text-muted-foreground">
        {m.minimumRole}: {role} · {m.permissions}: <span className="font-mono">{tool.permissions.join(', ')}</span>
      </p>
      {tool.inputs.length === 0 ? (
        <p className="text-xs text-muted-foreground">{m.noFields}</p>
      ) : (
        <details className="text-xs">
          <summary className="cursor-pointer text-muted-foreground">{m.fields(tool.inputs.length)}</summary>
          <table className="mt-2 w-full border-collapse text-left">
            <thead>
              <tr className="text-muted-foreground">
                <th className="py-1 pr-3 font-medium">{m.field}</th>
                <th className="py-1 pr-3 font-medium">{m.type}</th>
                <th className="py-1 font-medium" />
              </tr>
            </thead>
            <tbody>
              {tool.inputs.map((input) => (
                <tr key={input.name} className="border-t border-border align-top">
                  <td className="py-1 pr-3 font-mono">
                    {input.name}
                    <span className="ml-1 font-sans text-muted-foreground">({input.required ? m.required : m.optional})</span>
                  </td>
                  <td lang="en" className="py-1 pr-3 font-mono text-muted-foreground">
                    {input.type}
                  </td>
                  <td lang="en" className="py-1">
                    {input.description}
                  </td>
                </tr>
              ))}
            </tbody>
          </table>
        </details>
      )}
    </article>
  );
}
