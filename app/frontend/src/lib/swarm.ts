import type {
  AgySwarmMemberState,
  AgySwarmPost,
  AgySwarmSnapshot,
} from './types';

export interface SwarmGraphNode {
  name: string;
  role: string;
  state: AgySwarmMemberState;
  model: string;
  postCount: number;
  mentionCount: number;
}

export interface SwarmGraphEdge {
  from: string;
  to: string;
  count: number;
  lastSeq: number;
}

export interface SwarmGraph {
  nodes: SwarmGraphNode[];
  edges: SwarmGraphEdge[];
  maxSeq: number;
}

export interface SwarmPostFilterOptions {
  query?: string;
  member?: string;
  channel?: string;
}

/**
 * Formats a goal string as a native Google Antigravity `/swarm` command.
 * Does not wrap prompts for non-agy harnesses.
 */
export function buildAgySwarmCommand(goal: string): string {
  const trimmed = goal.trim();
  if (!trimmed) return '/swarm';
  return /^\/swarm(?:\s|$)/i.test(trimmed) ? trimmed : `/swarm ${trimmed}`;
}

/**
 * Returns true when `/swarm <arg>` should open the Antigravity Swarm Board UI
 * instead of sending a command to the agy session.
 */
export function isSwarmBoardCommand(arg: string): boolean {
  const lower = arg.trim().toLowerCase();
  return lower === '' || lower === 'board' || lower === 'open' || lower === 'ui' || lower === 'view';
}

function normalizeMentionName(raw: string): string {
  return raw.trim().replace(/^@+/, '');
}

/**
 * Builds the directed `@mention` communication graph from an Antigravity swarm snapshot,
 * optionally filtered to posts with `seq <= maxSeq` for timeline replay.
 */
export function buildSwarmGraph(snapshot: AgySwarmSnapshot, maxSeq?: number): SwarmGraph {
  let highestSeq = 0;
  for (const post of snapshot.posts) {
    if (post.seq > highestSeq) {
      highestSeq = post.seq;
    }
  }

  const nodeMap = new Map<string, SwarmGraphNode>();
  for (const member of snapshot.members) {
    if (!member.name) continue;
    nodeMap.set(member.name, {
      name: member.name,
      role: member.role || (member.name === 'coordinator' ? 'coordinator' : 'worker'),
      state: member.killed ? 'killed' : member.state,
      model: member.appliedModel || member.model || member.desiredModel || '',
      postCount: 0,
      mentionCount: 0,
    });
  }

  // Ensure all post authors appear even if absent from members snapshot (respecting maxSeq).
  const rosterNames = [...nodeMap.keys()];
  for (const post of snapshot.posts) {
    if (maxSeq !== undefined && post.seq > maxSeq) continue;
    if (post.agent && !nodeMap.has(post.agent)) {
      nodeMap.set(post.agent, {
        name: post.agent,
        role: post.agent === 'coordinator' ? 'coordinator' : 'worker',
        state: 'stopped',
        model: '',
        postCount: 0,
        mentionCount: 0,
      });
    }
  }

  const edgeMap = new Map<string, SwarmGraphEdge>();

  for (const post of snapshot.posts) {
    if (maxSeq !== undefined && post.seq > maxSeq) continue;

    const from = post.agent;
    if (from) {
      const authorNode = nodeMap.get(from);
      if (authorNode) {
        authorNode.postCount += 1;
      }
    }

    if (!from || !post.mentions || post.mentions.length === 0) continue;

    const targets = new Set<string>();
    for (const rawMention of post.mentions) {
      const name = normalizeMentionName(rawMention);
      if (!name) continue;
      if (name.toLowerCase() === 'all') {
        for (const candidate of rosterNames) {
          if (candidate !== from) {
            targets.add(candidate);
          }
        }
      } else if (name !== from) {
        targets.add(name);
      }
    }

    for (const to of targets) {
      let targetNode = nodeMap.get(to);
      if (!targetNode) {
        targetNode = {
          name: to,
          role: to === 'coordinator' ? 'coordinator' : 'worker',
          state: 'stopped',
          model: '',
          postCount: 0,
          mentionCount: 0,
        };
        nodeMap.set(to, targetNode);
      }
      targetNode.mentionCount += 1;

      const edgeKey = `${from}\u0000${to}`;
      const existing = edgeMap.get(edgeKey);
      if (existing) {
        existing.count += 1;
        if (post.seq > existing.lastSeq) {
          existing.lastSeq = post.seq;
        }
      } else {
        edgeMap.set(edgeKey, {
          from,
          to,
          count: 1,
          lastSeq: post.seq,
        });
      }
    }
  }

  return {
    nodes: [...nodeMap.values()],
    edges: [...edgeMap.values()].sort((a, b) => b.count - a.count || b.lastSeq - a.lastSeq),
    maxSeq: highestSeq,
  };
}

/**
 * Filters swarm board posts by free-text query, participating member, and optional channel.
 */
export function filterSwarmPosts(
  posts: readonly AgySwarmPost[],
  opts: SwarmPostFilterOptions = {},
): AgySwarmPost[] {
  const query = (opts.query ?? '').trim().toLowerCase();
  const member = (opts.member ?? '').trim();
  const memberNormalized = normalizeMentionName(member);
  const channel = (opts.channel ?? '').trim();

  return posts.filter((post) => {
    if (channel && post.channel !== channel) {
      return false;
    }

    if (memberNormalized) {
      const isAuthor = post.agent === memberNormalized;
      const isMentioned = Boolean(
        post.mentions?.some((m) => normalizeMentionName(m) === memberNormalized),
      );
      if (!isAuthor && !isMentioned) {
        return false;
      }
    }

    if (query) {
      const seqToken = `#${post.seq}`;
      const haystack = [
        post.text,
        post.agent,
        seqToken,
        post.kind ?? '',
      ]
        .join('\n')
        .toLowerCase();
      if (!haystack.includes(query)) {
        return false;
      }
    }

    return true;
  });
}

/**
 * Returns the latest post's `#seq`, author, and single-line trimmed snippet (<= 96 chars)
 * for the compact live swarm status row in ChatCanvas.
 */
export function latestPostSnippet(
  snapshot: AgySwarmSnapshot,
): { seq: number; agent: string; snippet: string } | null {
  if (!snapshot.posts || snapshot.posts.length === 0) {
    return null;
  }
  let latest = snapshot.posts[0];
  for (let i = 1; i < snapshot.posts.length; i += 1) {
    if (snapshot.posts[i].seq >= latest.seq) {
      latest = snapshot.posts[i];
    }
  }
  const singleLine = latest.text.replace(/\s+/g, ' ').trim();
  const snippet = singleLine.length > 96 ? `${singleLine.slice(0, 95)}…` : singleLine;
  return {
    seq: latest.seq,
    agent: latest.agent,
    snippet,
  };
}
