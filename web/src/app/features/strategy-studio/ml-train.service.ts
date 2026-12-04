import { HttpClient } from '@angular/common/http';
import { Injectable, inject } from '@angular/core';
import { Observable } from 'rxjs';

export interface MlTrainRequest {
  sources: string[];
  seed?: number;
  model_id?: string;
  model_version?: string;
}

export interface MlTrainJob {
  job_id: string;
  status: 'running' | 'passed' | 'rejected' | 'failed';
  sources: string[];
  output?: string;
  error?: string;
  artifact_manifest?: string;
  started_at: string;
  finished_at?: string;
}

@Injectable({ providedIn: 'root' })
export class MlTrainService {
  private readonly http = inject(HttpClient);

  start(request: MlTrainRequest): Observable<MlTrainJob> {
    return this.http.post<MlTrainJob>('/api/v1/ml/train', request);
  }

  get(jobId: string): Observable<MlTrainJob> {
    return this.http.get<MlTrainJob>(`/api/v1/ml/train/${jobId}`);
  }
}
