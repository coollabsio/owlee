//! The S3 client against the in-memory fake.

use owlee_server::s3::{S3Client, S3Config, S3Error};

use crate::fake_s3;

async fn client() -> (S3Client, fake_s3::FakeS3) {
    let (config, fake) = fake_s3::start().await;
    (S3Client::new(config).unwrap(), fake)
}

#[tokio::test]
async fn s3_put_and_get_round_trip_under_the_prefix() {
    let (client, fake) = client().await;
    client
        .put("replays/a b&c.bin", b"segment".to_vec())
        .await
        .unwrap();
    assert_eq!(fake.keys(), ["owlee/replays/a b&c.bin"]);
    assert_eq!(
        fake.get("owlee/replays/a b&c.bin").as_deref(),
        Some(b"segment".as_slice())
    );
    assert_eq!(
        client
            .get("replays/a b&c.bin", 1024)
            .await
            .unwrap()
            .as_deref(),
        Some(b"segment".as_slice())
    );
}

#[tokio::test]
async fn s3_get_of_a_missing_key_is_none() {
    let (client, _fake) = client().await;
    assert_eq!(client.get("missing", 1024).await.unwrap(), None);
}

#[tokio::test]
async fn s3_get_over_max_bytes_fails() {
    let (client, _fake) = client().await;
    client.put("large", vec![7; 1025]).await.unwrap();
    assert!(matches!(
        client.get("large", 1024).await,
        Err(S3Error::TooLarge { limit: 1024, .. })
    ));
    assert_eq!(
        client
            .get("large", 1025)
            .await
            .unwrap()
            .map(|body| body.len()),
        Some(1025)
    );
}

#[tokio::test]
async fn s3_delete_removes_the_object_and_ignores_a_missing_one() {
    let (client, fake) = client().await;
    client.put("a", b"x".to_vec()).await.unwrap();
    client.delete("a").await.unwrap();
    assert!(fake.keys().is_empty());
    client.delete("a").await.unwrap();
}

#[tokio::test]
async fn s3_list_pages_through_every_object_without_the_prefix() {
    let (client, fake) = client().await;
    fake.page_size(2);
    for name in [
        "maps/1",
        "maps/2",
        "maps/3",
        "maps/4",
        "maps/5",
        "replays/1",
    ] {
        client.put(name, b"x".to_vec()).await.unwrap();
    }
    let mut keys = Vec::new();
    let mut pages = 0;
    let mut after = None;
    loop {
        let page = client.list("maps/", after).await.unwrap();
        pages += 1;
        keys.extend(page.objects.into_iter().map(|object| object.key));
        after = page.next;
        if after.is_none() {
            break;
        }
    }
    assert_eq!(keys, ["maps/1", "maps/2", "maps/3", "maps/4", "maps/5"]);
    assert_eq!(pages, 3);
    assert_eq!(client.list("", None).await.unwrap().objects.len(), 2);
}

#[tokio::test]
async fn s3_list_returns_at_most_1000_keys_per_page() {
    let (client, _fake) = client().await;
    for index in 0..1001 {
        client
            .put(&format!("k/{index:04}"), Vec::new())
            .await
            .unwrap();
    }
    let first = client.list("k/", None).await.unwrap();
    assert_eq!(first.objects.len(), 1000);
    let second = client.list("k/", first.next).await.unwrap();
    assert_eq!(
        second
            .objects
            .iter()
            .map(|object| object.key.as_str())
            .collect::<Vec<_>>(),
        ["k/1000"]
    );
    assert_eq!(second.next, None);
}

#[tokio::test]
async fn s3_probe_succeeds_and_leaves_nothing_behind() {
    let (client, fake) = client().await;
    client.probe().await.unwrap();
    assert!(fake.keys().is_empty());
}

#[tokio::test]
async fn s3_probe_failures_have_a_readable_summary() {
    let (config, fake) = fake_s3::start().await;
    fake.fail(true);
    let error = S3Client::new(config.clone())
        .unwrap()
        .probe()
        .await
        .unwrap_err();
    assert_eq!(
        error.summary(),
        "the S3 request was refused (500 InternalError)"
    );

    fake.fail(false);
    let error = S3Client::new(S3Config {
        access_key_id: "other".to_owned(),
        ..config.clone()
    })
    .unwrap()
    .probe()
    .await
    .unwrap_err();
    assert_eq!(
        error.summary(),
        "the S3 request was refused (403 AccessDenied)"
    );

    let closed = tokio::net::TcpListener::bind("127.0.0.1:0").await.unwrap();
    let endpoint = format!("http://{}", closed.local_addr().unwrap());
    drop(closed);
    let error = S3Client::new(S3Config { endpoint, ..config })
        .unwrap()
        .probe()
        .await
        .unwrap_err();
    assert_eq!(
        error.summary(),
        "the connection to the storage endpoint failed"
    );
}
