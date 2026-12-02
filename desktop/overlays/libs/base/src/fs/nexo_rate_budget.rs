//! Non-blocking shared byte budget. The caller retries on its existing timer;
//! there is no sleep or waiter capable of blocking control/cancel messages.
use std::collections::VecDeque;
use std::time::{Duration, Instant};

pub const BURST_BYTES: usize = 32 * 1024;

pub struct ByteBudget {
    rate: u64,
    tokens: f64,
    updated: Instant,
    waiting: VecDeque<(u64, Instant)>,
}

impl ByteBudget {
    pub fn new(now: Instant) -> Self {
        Self { rate: 0, tokens: 0.0, updated: now, waiting: VecDeque::new() }
    }

    pub fn reserve(&mut self, rate: u64, job: u64, bytes: usize, now: Instant) -> bool {
        if self.rate != rate {
            self.rate = rate;
            self.tokens = BURST_BYTES as f64;
            self.updated = now;
        }
        if rate == 0 {
            self.waiting.clear();
            return true;
        }
        let elapsed = now.saturating_duration_since(self.updated).as_secs_f64();
        self.updated = now;
        self.tokens = (self.tokens + elapsed * rate as f64).min(BURST_BYTES as f64);
        // Each caller keeps its place while retrying. A successful read yields
        // its turn, so a faster timer cannot consume every refill ahead of the
        // other connections. Drop/cancel removes a waiter immediately; expiry
        // also covers jobs that stop requesting blocks while awaiting consent.
        self.waiting.retain(|(_, seen)| now.saturating_duration_since(*seen) < Duration::from_secs(2));
        if let Some((_, seen)) = self.waiting.iter_mut().find(|(id, _)| *id == job) {
            *seen = now;
        } else {
            self.waiting.push_back((job, now));
        }
        if self.waiting.front().map(|(id, _)| *id) != Some(job) { return false; }
        if self.tokens < bytes as f64 { return false; }
        self.tokens -= bytes as f64;
        self.waiting.pop_front();
        true
    }

    pub fn cancel(&mut self, job: u64) {
        self.waiting.retain(|(id, _)| *id != job);
    }

    pub fn refund(&mut self, rate: u64, bytes: usize) {
        // An outstanding read from an old rate must not credit a changed budget.
        if rate != 0 && self.rate == rate {
            self.tokens = (self.tokens + bytes as f64).min(BURST_BYTES as f64);
        }
    }
}

#[cfg(test)]
mod tests {
    use super::*;
    use std::time::Duration;

    #[test]
    fn multiple_jobs_share_a_rate_and_idle_does_not_build_unbounded_credit() {
        let now = Instant::now();
        let mut budget = ByteBudget::new(now);
        let rate = 128 * 1024;
        assert!(budget.reserve(rate, 1, BURST_BYTES, now));
        assert!(!budget.reserve(rate, 1, BURST_BYTES, now));
        assert!(!budget.reserve(rate, 1, BURST_BYTES, now + Duration::from_millis(249)));
        assert!(budget.reserve(rate, 1, BURST_BYTES, now + Duration::from_millis(250)));
        assert!(budget.reserve(rate, 1, BURST_BYTES, now + Duration::from_secs(60)));
        assert!(!budget.reserve(rate, 1, BURST_BYTES, now + Duration::from_secs(60)));
    }

    #[test]
    fn ten_second_transfer_stays_within_rate_plus_one_burst() {
        let start = Instant::now();
        let mut budget = ByteBudget::new(start);
        let mut sent = 0;
        let mut per_job = [0; 3];
        let rate = 64 * 1024;
        // Three competing jobs do not each receive their own allowance.
        for ms in 0..10000 {
            for id in 0..3 {
                if budget.reserve(rate, id as u64, BURST_BYTES, start + Duration::from_millis(ms)) {
                    sent += BURST_BYTES;
                    per_job[id] += BURST_BYTES;
                }
            }
        }
        assert!(sent as u64 <= rate * 10 + BURST_BYTES as u64);
        assert!(sent as u64 >= rate * 9);
        assert!(per_job.iter().all(|bytes| *bytes >= 5 * BURST_BYTES), "each job must progress: {:?}", per_job);
        assert!(per_job.iter().max().unwrap() - per_job.iter().min().unwrap() <= BURST_BYTES);
    }

    #[test]
    fn exhausted_budget_never_waits_and_cancelled_reads_refund() {
        let now = Instant::now();
        let mut budget = ByteBudget::new(now);
        let rate = 128 * 1024;
        assert!(budget.reserve(rate, 1, BURST_BYTES, now));
        // The same event-loop tick is free to process cancellation/control.
        for _ in 0..1000 { assert!(!budget.reserve(rate, 1, BURST_BYTES, now)); }
        budget.refund(rate, BURST_BYTES);
        assert!(budget.reserve(rate, 1, BURST_BYTES, now));
    }

    #[test]
    fn configuration_changes_and_unlimited_mode_do_not_get_stuck() {
        let now = Instant::now();
        let mut budget = ByteBudget::new(now);
        assert!(budget.reserve(65536, 1, BURST_BYTES, now));
        assert!(budget.reserve(0, 1, 128 * 1024, now));
        assert!(budget.reserve(131072, 1, BURST_BYTES, now));
        budget.refund(65536, BURST_BYTES);
        assert!(!budget.reserve(131072, 1, BURST_BYTES, now));
        assert!(budget.reserve(131072, 1, BURST_BYTES, now + Duration::from_millis(250)));
    }

    #[test]
    fn cancelling_the_head_waiter_immediately_unblocks_the_next_job() {
        let now = Instant::now();
        let mut budget = ByteBudget::new(now);
        let rate = 128 * 1024;
        assert!(budget.reserve(rate, 1, BURST_BYTES, now));
        assert!(!budget.reserve(rate, 2, BURST_BYTES, now));
        assert!(!budget.reserve(rate, 3, BURST_BYTES, now));
        budget.cancel(2);
        assert!(!budget.reserve(rate, 1, BURST_BYTES, now + Duration::from_millis(250)));
        assert!(budget.reserve(rate, 3, BURST_BYTES, now + Duration::from_millis(250)));
    }

    #[test]
    fn inactive_waiter_expires_without_suspending_active_jobs() {
        let start = Instant::now();
        let mut budget = ByteBudget::new(start);
        let rate = 128 * 1024;
        assert!(budget.reserve(rate, 1, BURST_BYTES, start));
        assert!(!budget.reserve(rate, 2, BURST_BYTES, start));
        // Job 2 stops requesting without a drop (e.g. a consent dialog).
        let mut made_progress = false;
        for ms in (250..=2250).step_by(250) {
            made_progress |= budget.reserve(rate, 3, BURST_BYTES, start + Duration::from_millis(ms));
        }
        assert!(made_progress);
    }
}
