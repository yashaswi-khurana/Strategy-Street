import {
  ActivatedRouteSnapshot,
  BaseRouteReuseStrategy,
  DetachedRouteHandle,
} from '@angular/router';

/**
 * Keeps the /chart route detached in memory across page navigation so multi-chart
 * layouts, loaded bars, zoom/scroll state, and stream subscriptions survive tab/page switches.
 */
export class ChartRouteReuseStrategy extends BaseRouteReuseStrategy {
  private storedHandle: DetachedRouteHandle | null = null;

  override shouldDetach(route: ActivatedRouteSnapshot): boolean {
    return route.routeConfig?.path === 'chart';
  }

  override store(
    route: ActivatedRouteSnapshot,
    handle: DetachedRouteHandle | null,
  ): void {
    if (route.routeConfig?.path === 'chart') {
      this.storedHandle = handle;
    }
  }

  override shouldAttach(route: ActivatedRouteSnapshot): boolean {
    return route.routeConfig?.path === 'chart' && this.storedHandle !== null;
  }

  override retrieve(route: ActivatedRouteSnapshot): DetachedRouteHandle | null {
    return route.routeConfig?.path === 'chart' ? this.storedHandle : null;
  }
}
