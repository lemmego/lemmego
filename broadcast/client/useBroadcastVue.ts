// A Vue composable over the client.
//
// Every browser global it touches is reached inside onMounted, and in Vue that
// is the guarantee that matters rather than a tidiness rule: a component's
// setup() runs during server-side rendering and its mounted hook does not. So
// this is inert in a renderer. Reading window during setup is the bug that has
// already cost this project a day — on a page that read window.location.search
// while rendering and answered 500 from the renderer.

import { onMounted, onUnmounted, ref, toValue, watch, type MaybeRefOrGetter, type Ref } from "vue";
import {
  broadcastDefaults,
  connect,
  type ConnectOptions,
  type Connection,
  type ConnectionState,
  type Handlers,
  type Member,
  type PresenceHandlers,
} from "./broadcast";

/**
 * Subscribe to a channel for as long as the component is mounted.
 *
 * The channel may be a string, a ref or a getter, so a component whose channel
 * comes from a prop resubscribes when that prop changes and stays subscribed
 * when anything else does.
 *
 * There is deliberately no equivalent of the React hook's ref indirection, and
 * that is a property of Vue rather than something left out: setup() runs once
 * per component, so the handlers object is already stable for the component's
 * lifetime. React keeps them in a ref because its component function re-runs
 * on every render and hands over a fresh object each time.
 *
 * `onResync` and `onStateChange` belong to the connection and not to the
 * subscription, and the connection is shared per tab — so when a second
 * component subscribes, the first one's callbacks are the ones that run. Put
 * anything that must happen per component in a handler.
 */
export function useBroadcast(
  channel: MaybeRefOrGetter<string | null | undefined>,
  handlers: Handlers,
  options: ConnectOptions = {},
): void {
  let unsubscribe: (() => void) | null = null;

  const open = (name: string | null | undefined) => {
    // Always drop the previous subscription first. A channel that changes
    // from one name to another would otherwise leave the old one delivering,
    // which looks like a page showing somebody else's events.
    unsubscribe?.();
    unsubscribe = null;
    if (!name) return;
    unsubscribe = sharedConnection(options).subscribe(name, handlers);
  };

  onMounted(() => {
    open(toValue(channel));
    // Created inside onMounted, so it is never set up in a server renderer,
    // and stopped with the component because this is still its effect scope.
    watch(() => toValue(channel), open);
  });

  onUnmounted(() => {
    unsubscribe?.();
    unsubscribe = null;
  });
}

/**
 * Join a presence channel ("presence-…") for as long as the component is
 * mounted, and return who is on it — everybody, you included — kept current
 * as people come and go. `handlers` hear the changes, and `events` the
 * channel's ordinary events, if it has any. The channel may be a ref or a
 * getter, as useBroadcast's may.
 */
export function usePresence(
  channel: MaybeRefOrGetter<string | null | undefined>,
  handlers: PresenceHandlers = {},
  events: Handlers = {},
  options: ConnectOptions = {},
): Ref<Member[]> {
  const members = ref<Member[]>([]);
  let unsubscribe: (() => void) | null = null;

  const open = (name: string | null | undefined) => {
    unsubscribe?.();
    unsubscribe = null;
    members.value = [];
    if (!name) return;
    const connection = sharedConnection(options);
    unsubscribe = connection.subscribe(name, events, {
      here: (list) => {
        members.value = list;
        handlers.here?.(list);
      },
      joining: (member) => {
        members.value = connection.members(name);
        handlers.joining?.(member);
      },
      leaving: (member) => {
        members.value = connection.members(name);
        handlers.leaving?.(member);
      },
    });
  };

  onMounted(() => {
    open(toValue(channel));
    watch(() => toValue(channel), open);
  });
  onUnmounted(() => {
    unsubscribe?.();
    unsubscribe = null;
  });
  return members;
}

/**
 * The state of the tab's shared connection — "connecting", "open" or
 * "closed" — for a component that shows whether it is live. Every component
 * using it hears the state, unlike ConnectOptions.onStateChange, which only
 * the component that opened the connection does. It reports the connection,
 * not one channel.
 */
export function useBroadcastState(options: ConnectOptions = {}): Ref<ConnectionState> {
  const state = ref<ConnectionState>("closed");
  let stop: (() => void) | null = null;
  onMounted(() => {
    stop = listenToState(options, (next) => {
      state.value = next;
    });
  });
  onUnmounted(() => stop?.());
  return state;
}

// One connection per transport and prefix, shared by every composable.
//
// A connection per component would open one HTTP connection per component,
// and a browser caps an origin at about six over HTTP/1.1 — so three
// components with a stream each would starve the page's own requests.
//
// Kept per key rather than replaced, because replacing closed a connection
// that other mounted components were still subscribed through, and nothing
// told them. Choose the transport once with configureBroadcast and there is
// one key, and one connection.
const shared = new Map<string, Connection>();

// Who wants to hear a shared connection's state, per key. The connection takes
// one onStateChange — the first caller's — so useBroadcastState listens here
// instead, beside it.
const stateListeners = new Map<string, Set<(state: ConnectionState) => void>>();

function connectionKey(options: ConnectOptions): { key: string; prefix: string; transport: "sse" | "ws" } {
  const fallback = broadcastDefaults();
  const prefix = options.prefix ?? fallback.prefix;
  const transport = options.transport ?? fallback.transport;
  return { key: `${prefix}:${transport}`, prefix, transport };
}

function sharedConnection(options: ConnectOptions): Connection {
  const { key, prefix, transport } = connectionKey(options);
  let connection = shared.get(key);
  if (!connection) {
    connection = connect({
      ...options,
      prefix,
      transport,
      onStateChange: (state) => {
        options.onStateChange?.(state);
        for (const listener of stateListeners.get(key) ?? []) listener(state);
      },
    });
    shared.set(key, connection);
  }
  return connection;
}

// listenToState registers a state listener for the connection options name,
// calls it with the state now, and returns the way to stop.
function listenToState(options: ConnectOptions, listener: (state: ConnectionState) => void): () => void {
  const { key } = connectionKey(options);
  let listeners = stateListeners.get(key);
  if (!listeners) {
    listeners = new Set();
    stateListeners.set(key, listeners);
  }
  listeners.add(listener);
  listener(shared.get(key)?.state() ?? "closed");
  return () => listeners?.delete(listener);
}
