export interface CoordinatorHealth {
  available: boolean;
  version?: string;
}

export interface DependencyHealth {
  status: string;
  checked_at?: string;
  error?: string;
}

export interface DependenciesHealth {
  nats: DependencyHealth;
  sqlite: DependencyHealth;
  object_storage: DependencyHealth;
}

export interface HealthSnapshot {
  checked_at: string;
  cursor: string;
  coordinator: CoordinatorHealth;
  dependencies: DependenciesHealth;
}

export interface OverviewWorkers {
  idle: number;
  busy: number;
  paused: number;
  offline: number;
  stale: number;
}

export interface OverviewJobs {
  pending: number;
  assigned: number;
  running: number;
  completed: number;
  failed: number;
  canceled: number;
}

export interface OverviewSnapshot extends HealthSnapshot {
  workers: OverviewWorkers;
  jobs: OverviewJobs;
}

export interface WorkerAppliedAvailability {
  applied_mode: string | null;
  applied_revision: number;
  reported_at: string | null;
  current: boolean;
}

export interface MonitorWorker {
  id: string;
  hostname?: string;
  gpu_model?: string;
  vram_bytes?: number;
  capabilities?: string[];
  state?: string | null;
  registered_at?: string | null;
  last_seen?: string | null;
  availability?: Partial<WorkerAppliedAvailability> | null;
  /**
   * Optional flags accepted from task-2 backend projections. The UI renders
   * unavailable/stale markers whether they arrive as flags or can be inferred
   * from missing/offline data.
   */
  stale?: boolean;
  data_stale?: boolean;
  unavailable?: boolean;
}

export interface MonitorJob {
  id: string;
  type: string;
  state: string;
  worker_id?: string;
  document_id?: string;
  progress: number;
  attempts: number;
  last_error?: string;
  created_at?: string;
  updated_at?: string;
  started_at?: string | null;
  finished_at?: string | null;
}

export interface JobsListResponse {
  items: MonitorJob[];
  next_cursor: string | null;
  cursor: string;
}

export interface WorkersListResult {
  items: MonitorWorker[];
  cursor?: string;
}

export interface AvailabilityUpdatedEvent {
  worker_id: string;
  desired_mode: string;
  revision: number;
  updated_at: string;
}

export interface HealthUpdatedEvent {
  checked_at: string;
  coordinator: CoordinatorHealth;
  dependencies: DependenciesHealth;
}
