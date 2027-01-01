import Base

# Executable specification. These predicates describe decisions, not the Go
# filesystem, cryptography, RPC transport or operating system themselves.
def change(locked: Bool, validated: Bool, stopped: Bool, recoverable: Bool) -> Bool:
  locked && (validated && (stopped && recoverable))

def publish(complete: Bool, verified: Bool, fresh: Bool, owned: Bool) -> Bool:
  complete && (verified && (fresh && owned))

def authenticate(known: Bool, signed: Bool, fresh: Bool) -> Bool:
  known && (signed && fresh)

def deliver(enabled: Bool, changed: Bool, due: Bool) -> Bool:
  enabled && (changed || due)

def record_delivery(previous: Nat, candidate: Nat, success: Bool) -> Nat:
  match success:
    case False{}: previous
    case True{}: candidate

type Service is Data:
  Active{}
  Inactive{}
  Failed{}
  NotFound{}
  Activating{}
  Deactivating{}
  Reloading{}
  Maintenance{}
  Refreshing{}
  Unknown{}

def stopped(s: Service) -> Bool:
  match s:
    case Inactive{}: True{}
    case Failed{}: True{}
    case NotFound{}: True{}
    case _: False{}

type Path is Data:
  Nom{}
  Network{}
  Consensus{}
  Cache{}
  Log{}
  Wallet{}
  Config{}
  Other{}

def backup_path(p: Path) -> Bool:
  match p:
    case Nom{}: True{}
    case Network{}: True{}
    case Consensus{}: True{}
    case Cache{}: True{}
    case _: False{}

def resync_path(p: Path) -> Bool:
  match p:
    case Nom{}: True{}
    case Network{}: True{}
    case Consensus{}: True{}
    case Cache{}: True{}
    case Log{}: True{}
    case _: False{}

def archive_entry(contained: Bool, safe_type: Bool, allowed: Bool) -> Bool:
  contained && (safe_type && allowed)

# Number of oldest archives pruned after sorting newest first.
def prune_count(count: Nat, keep: Nat) -> Nat:
  match count keep:
    case 0n _: 0n
    case 1n+n 0n: 1n+n
    case 1n+n 1n+k: prune_count(n, k)

def minimum(a: Nat, b: Nat) -> Nat:
  match a b:
    case 0n _: 0n
    case 1n+x 0n: 0n
    case 1n+x 1n+y: 1n+minimum(x, y)

type Schedule is Data:
  Schedule{enabled: Bool, fresh: Bool}
type ScheduleEvent is Data:
  Pause{}
  Resume{}
  Edit{}
  Tick{}

def schedule_step(s: Schedule, e: ScheduleEvent) -> Schedule:
  match s e:
    case Schedule{enabled, fresh} Pause{}: Schedule{False{}, False{}}
    case Schedule{enabled, fresh} Resume{}: Schedule{True{}, False{}}
    case Schedule{enabled, fresh} Edit{}: Schedule{enabled, False{}}
    case _ Tick{}: s

def schedule_run(events: +List<ScheduleEvent>, s: Schedule) -> Schedule:
  match events:
    case Nil{}: s
    case Con{e, tail}: schedule_run(tail, schedule_step(s, e))

def scheduled(s: Schedule, locked: Bool) -> Bool:
  match s:
    case Schedule{enabled, fresh}: fresh && (enabled && locked)

type Handoff is Data:
  Handoff{source: Bool, destination: Bool}
type HandoffEvent is Data:
  BlockSource{}
  ActivateDestination{}
  BlockDestination{}
  ReturnSource{}
  TransferFailed{}

def handoff_step(s: Handoff, e: HandoffEvent) -> Handoff:
  match s e:
    case Handoff{source, destination} BlockSource{}: Handoff{False{}, destination}
    case Handoff{False{}, destination} ActivateDestination{}: Handoff{False{}, True{}}
    case Handoff{True{}, destination} ActivateDestination{}: Handoff{True{}, destination}
    case Handoff{source, destination} BlockDestination{}: Handoff{source, False{}}
    case Handoff{source, False{}} ReturnSource{}: Handoff{True{}, False{}}
    case Handoff{source, True{}} ReturnSource{}: Handoff{source, True{}}
    case _ TransferFailed{}: s

def handoff_run(events: +List<HandoffEvent>, s: Handoff) -> Handoff:
  match events:
    case Nil{}: s
    case Con{e, tail}: handoff_run(tail, handoff_step(s, e))

def dual_active(s: Handoff) -> Bool:
  match s:
    case Handoff{source, destination}: source && destination

type Outcome is Data:
  Healthy{}
  Syncing{}
  Stalled{}
  Uncertain{}
  Unhealthy{}

def passed(o: Outcome) -> Bool:
  match o:
    case Healthy{}: True{}
    case Syncing{}: True{}
    case _: False{}

# Whether an unchanged chain height proves a stall: only after a long enough
# wait, or when a synced node's newest momentum is already old.
def shows_stall(waited: Bool, old_frontier: Bool) -> Bool:
  match waited old_frontier:
    case False{} False{}: False{}
    case _ _: True{}

def quiet_outcome(stall: Bool) -> Outcome:
  match stall:
    case True{}: Stalled{}
    case False{}: Uncertain{}

def without_progress(waited: Bool, old_frontier: Bool) -> Outcome:
  quiet_outcome(shows_stall(waited, old_frontier))

def progress(stable: Bool, reachable: Bool, identified: Bool, increasing: Bool) -> Bool:
  stable && (reachable && (identified && increasing))

def effective(configured: Maybe<&2, Nat>, fallback: Nat) -> Nat:
  match configured:
    case None{}: fallback
    case Some{x}: x

def precedence(flag: Maybe<&2, Nat>, env: Maybe<&2, Nat>, fallback: Nat) -> Nat:
  effective(flag, effective(env, fallback))

def save(old: Nat, new: Nat, valid: Bool) -> Nat:
  match valid:
    case False{}: old
    case True{}: new

type Text is Data:
  Public{value: Nat}
  Secret{value: Nat}
  Redacted{}

def redact(t: Text) -> Text:
  match t:
    case Secret{value}: Redacted{}
    case _: t

def expose(t: Text) -> Bool:
  match t:
    case Secret{value}: True{}
    case _: False{}

def ready(history: Bool, current: Bool, continuous: Bool, complete: Bool) -> Bool:
  history && (current && (continuous && complete))

type AlertKind is Data:
  Rule{}
  Event{}
  Unrecognized{}
type AlertState is Data:
  Firing{}
  Recovered{}
  Info{}
  InvalidState{}
type Severity is Data:
  Critical{}
  Warning{}
  Informational{}
  InvalidSeverity{}

def valid_alert(kind: AlertKind, state: AlertState, severity: Severity, bounded: Bool) -> Bool:
  match kind state severity:
    case Unrecognized{} _ _: False{}
    case Event{} Info{} Informational{}: bounded
    case Event{} _ _: False{}
    case Rule{} InvalidState{} _: False{}
    case Rule{} _ InvalidSeverity{}: False{}
    case Rule{} _ _: bounded

def step_count(calls: Nat) -> Nat:
  1n+calls

# Reversible writes retain the previous value on an unsuccessful commit.
def commit(old: Nat, staged: Nat, success: Bool) -> Nat:
  match success:
    case False{}: old
    case True{}: staged

type OrchPath is Data:
  OrchEvents{}
  OrchQueues{}
  OrchConfig{}
  OrchTss{}
  OrchProducer{}
  OrchVotes{}
  OrchOther{}

def orchestrator_sync_path(p: OrchPath) -> Bool:
  match p:
    case OrchEvents{}: True{}
    case OrchQueues{}: True{}
    case _: False{}


type Engine is Data:
  LevelDB{}
  Pebble{}
  UnknownEngine{}

def data_compatible(binary_engine: Engine, data_engine: Engine) -> Bool:
  match binary_engine data_engine:
    case LevelDB{} LevelDB{}: True{}
    case Pebble{} Pebble{}: True{}
    case _ _: False{}

def data_only_allowed(binary_engine: Engine, data_engine: Engine) -> Bool:
  match binary_engine data_engine:
    case Pebble{} Pebble{}: True{}
    case Pebble{} _: False{}
    case LevelDB{} Pebble{}: False{}
    case LevelDB{} _: True{}
    case UnknownEngine{} _: True{}

def upgrade_needs_resync(current_engine: Engine, target_engine: Engine, has_data: Bool) -> Bool:
  match current_engine target_engine has_data:
    case _ _ False{}: False{}
    case LevelDB{} LevelDB{} True{}: False{}
    case Pebble{} Pebble{} True{}: False{}
    case _ Pebble{} True{}: True{}
    case Pebble{} LevelDB{} True{}: True{}
    case _ _ True{}: False{}

def upgrade_allowed(needs_resync: Bool, resync_approved: Bool, restore_point_ready: Bool) -> Bool:
  match needs_resync:
    case False{}: restore_point_ready
    case True{}: restore_point_ready && resync_approved

# Which node a binary is. Original is v0.0.x and Current is go-zenon today;
# Unofficial shares Current's storage engine but not its chain data.
type Node is Data:
  Original{}
  Current{}
  Unofficial{}
  UnknownNode{}

def node_engine(node: Node) -> Engine:
  match node:
    case Original{}: LevelDB{}
    case Current{}: Pebble{}
    case Unofficial{}: Pebble{}
    case UnknownNode{}: UnknownEngine{}

# Chain data never moves between Current and another node, in either direction,
# even when the replacement cannot be identified.
# All other replacements follow the storage engine rule above.
def replaced_chain_unusable(installed: Node, target: Node, current_engine: Engine) -> Bool:
  match installed target:
    case Current{} UnknownNode{}: True{}
    case _ UnknownNode{}: False{}
    case Current{} Current{}: upgrade_needs_resync(current_engine, node_engine(Current{}), True{})
    case _ Current{}: True{}
    case Current{} _: True{}
    case _ Original{}: upgrade_needs_resync(current_engine, node_engine(Original{}), True{})
    case _ Unofficial{}: upgrade_needs_resync(current_engine, node_engine(Unofficial{}), True{})

def install_needs_resync(installed: Node, target: Node, current_engine: Engine, has_data: Bool) -> Bool:
  has_data && replaced_chain_unusable(installed, target, current_engine)

# Whether an installed node may open data saved by another without its binary.
# An unidentified installed node establishes no conflict.
def saved_data_allowed(installed: Node, saved: Node) -> Bool:
  match installed saved:
    case UnknownNode{} _: True{}
    case Current{} Current{}: True{}
    case Current{} _: False{}
    case _ Current{}: False{}
    case _ _: True{}

# A published release is final only without the prerelease flag and without a
# version suffix such as -rc1. v0.0.x releases never count.
def final_release(node: Node, prerelease: Bool, suffixed: Bool) -> Bool:
  match node prerelease suffixed:
    case Current{} False{} False{}: True{}
    case _ _ _: False{}

# Whether a deploy without --release installs the final release instead of
# building from source.
def deploys_release(source_chosen: Bool, node_installed: Bool, final: Bool) -> Bool:
  match source_chosen node_installed:
    case False{} False{}: final
    case _ _: False{}

# Height left after removing count momentums; 0n means the request is refused.
# Height 1 is genesis and is never removed.
def subtract(n: Nat, count: Nat) -> Nat:
  match n count:
    case 0n _: 0n
    case 1n+p 0n: 1n+p
    case 1n+p 1n+c: subtract(p, c)

def rollback_target(frontier: Nat, count: Nat) -> Nat:
  match count:
    case 0n: 0n
    case 1n+c: subtract(frontier, 1n+c)

def rollback_allowed(supported: Bool, stopped: Bool, planned: Bool) -> Bool:
  supported && (stopped && planned)
