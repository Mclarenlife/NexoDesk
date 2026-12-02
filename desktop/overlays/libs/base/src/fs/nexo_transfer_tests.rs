//! Regression at the TransferJob boundary shared by direct and CM send loops.
use super::*;

const RATE: u64 = 128 * 1024;

fn exhaust_budget() {
    let now = std::time::Instant::now();
    let mut state = NEXO_UPLOAD_BUDGET.lock().unwrap();
    state.checked = Some(now);
    state.rate = RATE;
    state.budget = nexo_rate_budget::ByteBudget::new(now);
    assert!(state.budget.reserve(RATE, u64::MAX, nexo_rate_budget::BURST_BYTES, now));
}

fn refill_budget() {
    let mut state = NEXO_UPLOAD_BUDGET.lock().unwrap();
    state.checked = Some(std::time::Instant::now());
    state.budget.refund(RATE, nexo_rate_budget::BURST_BYTES);
}

#[tokio::test]
async fn nexo_throttled_transfer_never_reports_eof_or_loses_file_bytes() {
    let payload: Vec<u8> = (0..(nexo_rate_budget::BURST_BYTES * 2 + 17))
        .map(|n| ((n * 19 + n / 7) % 251) as u8).collect();
    // Memory streams are used without overwrite negotiation. File streams must
    // remain safe with both legacy and current peer negotiation settings.
    for (memory, overwrite_detection) in [(true, false), (false, false), (false, true)] {
        let filename = std::env::temp_dir().join(format!(
            "nexodesk-rate-{}-{}-{}.bin", std::process::id(), memory, overwrite_detection));
        let source = if memory {
            DataSource::MemoryCursor(Cursor::new(payload.clone()))
        } else {
            std::fs::write(&filename, &payload).unwrap();
            DataSource::FilePath(filename.clone())
        };
        let mut job = TransferJob::new_read(901, JobType::Generic, String::new(),
            source, 0, false, false, overwrite_detection).unwrap();
        let mut received = Vec::new();
        while received.len() < payload.len() {
            assert!(!job.open_data_stream().await.unwrap());
            job.file_confirmed = true;
            exhaust_budget();
            assert!(job.read().await.unwrap().is_none(), "budget should defer this read");
            assert!(!job.job_completed(), "throttling is pending, not EOF: memory={}, overwrite={}", memory, overwrite_detection);
            assert_eq!(job.finished_size(), received.len() as u64);

            refill_budget();
            let block = job.read().await.unwrap().expect("a refill must resume the same job");
            received.extend(if block.compressed { decompress(&block.data) } else { block.data.to_vec() });
        }
        assert_eq!(received, payload, "every byte must survive the throttled transfer");
        // Exercise real final read/empty-block transitions, not a fabricated EOF.
        let mut completed = false;
        for _ in 0..3 {
            let eof = job.open_data_stream().await.unwrap();
            if !eof { job.file_confirmed = true; }
            refill_budget();
            if job.read().await.unwrap().is_none() && job.job_completed() {
                completed = true;
                break;
            }
        }
        assert!(completed, "throttled flag must clear when the real EOF arrives");
        drop(job);
        if !memory { std::fs::remove_file(filename).unwrap(); }
    }
    // Leave normal configuration polling enabled after the regression test.
    NEXO_UPLOAD_BUDGET.lock().unwrap().checked = None;
}
