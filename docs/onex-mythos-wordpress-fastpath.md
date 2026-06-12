# ONEX Mythos WordPress Fast Path

The WordPress fast path adds structured detection helpers for common WordPress signals:

- generator meta tags
- `wp-content/themes/*`
- `wp-content/plugins/*`
- REST API exposure
- XML-RPC presence

From there the system can prioritize:

- user enumeration checks
- XML-RPC exposure
- author enumeration
- admin and login surface review
- debug log and metadata exposure

This is intended to stop the old behavior where the agent would get trapped in fragile shell scraping or `redirect_to` loops before building a usable WordPress attack surface.
