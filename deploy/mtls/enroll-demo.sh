#!/usr/bin/env bash
# Enrolment demo (FEAT-8): create a join token for agent-02 with pheromone-ctl
# and start an agent that enrols with it. Run via `make compose-enroll-demo`
# after `make compose-up-mtls`. Development only.
set -euo pipefail

log_info() { echo "ℹ $*"; }
log_error() { echo "✗ $*" >&2; }

compose=(docker compose -f docker-compose.yml -f docker-compose.mtls.yml)
mkdir -p deploy/enrolled/agent-02
chmod 700 deploy/enrolled/agent-02

token=""
if [[ -f deploy/enrolled/agent-02/agent.pem ]]; then
  log_info "agent-02 is already enrolled (deploy/enrolled/agent-02/agent.pem); starting it"
else
  session=$("${compose[@]}" --profile testing run --rm -T pheromone-ctl login --username admin --password admin \
    | sed -n 's/.*PHEROMONE_CTL_TOKEN=//p' | tail -1)
  if [[ -z "$session" ]]; then
    log_error "could not log in with pheromone-ctl (is the stack up? make compose-up-mtls)"
    exit 1
  fi
  token=$("${compose[@]}" --profile testing run --rm -T -e PHEROMONE_CTL_TOKEN="$session" pheromone-ctl \
    --output json enroll token create --agent agent-02 --ttl 15m \
    | sed -n 's/.*"join_token": *"\([^"]*\)".*/\1/p')
  if [[ -z "$token" ]]; then
    log_error "could not create a join token"
    exit 1
  fi
  log_info "created a one-time join token for agent-02"
fi

PHEROMONE_ENROLL_TOKEN="$token" "${compose[@]}" --profile enroll up -d pheromone-agent-enroll
log_info "started agent-02; check with pheromone-ctl: enroll list, and agents list"
