# The stack's own nginx (stockcount-proxy:<release>) for the Tenant Console's stacks: the
# portal, /api and /ws behind one name. nginx-proxy on the box routes the client's subdomain
# to it. The GitHub-deployed stacks (SPAR, Maflam) mount nginx.conf instead.
FROM nginx:alpine
COPY nginx.conf /etc/nginx/nginx.conf
