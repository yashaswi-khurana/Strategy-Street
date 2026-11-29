export interface AppEnvironment {
  production: boolean;
  apiBaseUrl: string;
  wsBaseUrl: string;
}

export const environment: AppEnvironment = {
  production: false,
  apiBaseUrl: '',
  wsBaseUrl: '',
};
